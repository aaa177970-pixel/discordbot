package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/bwmarrin/discordgo"

	gh "discordbot/generator/generation_handling"
	jh "discordbot/generator/json_handling"
)

const (
	dbFile   = "stats.json"
	cfgFile  = "config.json" // your saved token and user ID
	maxInput = 8 << 20
	blockDB  = "C:/Users/artkt/Downloads/blocks.json" // where Map_textures_to_json writes
)

type UserStats struct {
	Username        string         `json:"username"`
	FirstUsed       time.Time      `json:"first_used"`
	LastUsed        time.Time      `json:"last_used"`
	Uses            int            `json:"uses"`
	Failures        int            `json:"failures"`
	BytesDownloaded int            `json:"bytes_downloaded"`
	BytesStored     int            `json:"bytes_stored"`
	Seconds         float64        `json:"total_processing_seconds"`
	Servers         map[string]int `json:"servers"`
}

var slots = make(chan struct{}, 4) // conversions running at once

var (
	ownerID    string
	mu         sync.Mutex
	lastUse    = map[string]time.Time{}
	blocks     map[string][]uint64
	httpClient = &http.Client{Timeout: 20 * time.Second}
)

type Config struct {
	Token   string `json:"token"`
	OwnerID string `json:"owner_id"`
}

// loadConfig reads config.json, or asks for the values if there is none.
// The second result is true when the values still need saving.
func loadConfig() (Config, bool, error) {
	var c Config
	raw, err := os.ReadFile(cfgFile)
	if err == nil {
		if err := json.Unmarshal(raw, &c); err != nil || c.Token == "" || c.OwnerID == "" {
			return c, false, errors.New("config.json is broken, delete it and start again")
		}
		return c, false, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return c, false, err
	}

	in := bufio.NewReader(os.Stdin)
	ask := func(question string) string {
		fmt.Print(question)
		line, _ := in.ReadString('\n')
		return strings.Trim(line, " \t\r\n\"'")
	}
	c.Token = ask("Bot token (from the Bot page): ")
	c.OwnerID = ask("Your user ID (numbers only): ")
	if c.Token == "" || c.OwnerID == "" || strings.Trim(c.OwnerID, "0123456789") != "" {
		return c, false, errors.New("need a bot token and a numeric user ID")
	}
	return c, true, nil
}

func saveConfig(c Config) error {
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(cfgFile, raw, 0o600)
}

func logUsage(m *discordgo.MessageCreate, ok bool, in, out int, took time.Duration) error {
	mu.Lock()
	defer mu.Unlock()

	db := map[string]*UserStats{}
	raw, err := os.ReadFile(dbFile)
	if err == nil {
		if err := json.Unmarshal(raw, &db); err != nil {
			return err // never overwrite a database we can't read
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	u := db[m.Author.ID]
	if u == nil {
		u = &UserStats{FirstUsed: time.Now().UTC(), Servers: map[string]int{}}
		db[m.Author.ID] = u
	}
	u.Username = m.Author.Username
	u.LastUsed = time.Now().UTC()
	u.Uses++
	if !ok {
		u.Failures++
	}
	u.BytesDownloaded += in
	u.BytesStored += out
	u.Seconds += took.Seconds()
	u.Servers[m.GuildID]++

	raw, err = json.MarshalIndent(db, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(dbFile+".tmp", raw, 0o600); err != nil {
		return err
	}
	return os.Rename(dbFile+".tmp", dbFile)
}

// imageURL returns the first image attached to or embedded in a message.
func imageURL(msg *discordgo.Message) string {
	for _, a := range msg.Attachments {
		if strings.HasPrefix(a.ContentType, "image/") {
			return a.URL
		}
	}
	for _, e := range msg.Embeds {
		if e.Image != nil && e.Image.ProxyURL != "" {
			return e.Image.ProxyURL
		}
		if e.Thumbnail != nil && e.Thumbnail.ProxyURL != "" {
			return e.Thumbnail.ProxyURL
		}
	}
	return ""
}

func download(url string) ([]byte, error) {
	res, err := httpClient.Get(url)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errors.New("download failed: " + res.Status)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxInput+1))
	if err == nil && len(data) > maxInput {
		err = errors.New("image is over 8 MB")
	}
	return data, err
}

// makePixelArt shrinks the image, runs Check_image on it and returns JSON.
func makePixelArt(data []byte, outPath string, palette map[string][]uint64, req sizeReq) (result []byte, err error) {
	// Check_image panics on errors, so turn a panic into an error.
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("generator: %v", r)
		}
	}()

	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 20_000_000/cfg.Height {
		return nil, errors.New("image dimensions not allowed")
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}

	b := src.Bounds()
	w, h := req.dims(b.Dx(), b.Dy())
	small := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			small.Set(x, y, src.At(b.Min.X+x*b.Dx()/w, b.Min.Y+y*b.Dy()/h))
		}
	}

	// Check_image takes a path, so write the small image to a temp file.
	tmp, err := os.CreateTemp("", "pixel-*.png")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	err = png.Encode(tmp, small)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}

	grid := gh.Check_image(tmp.Name(), palette)

	jh.Save_grid_to_json(outPath, grid)
	return os.ReadFile(outPath)
}

func onMessage(s *discordgo.Session, m *discordgo.MessageCreate) {
	mentioned := strings.Contains(m.Content, "<@"+ownerID+">") ||
		strings.Contains(m.Content, "<@!"+ownerID+">")
	if m.Author == nil || m.Author.Bot || !mentioned {
		return
	}
	if isBanned(m.Author.ID) {
		return
	}
	if hasWord(m.Content, "stats") {
		sendStats(s, m)
		return
	}
	if hasWord(m.Content, "role") {
		sendRole(s, m)
		return
	}
	if m.MessageReference == nil {
		return
	}

	original := m.ReferencedMessage
	if original == nil {
		var err error
		original, err = s.ChannelMessage(m.MessageReference.ChannelID, m.MessageReference.MessageID)
		if err != nil {
			log.Println("fetch reply:", err)
			return
		}
	}
	if hasWord(m.Content, "map") {
		mapPack(s, m, original)
		return
	}
	url := imageURL(original)
	if url == "" {
		return
	}

	palette := blocks // the default blocks.json
	if name, asked := textureName(m.Content); asked {
		own, err := loadPack(m.Author.ID, name)
		if err != nil {
			log.Println("pack:", err)
			reply(s, m, "I couldn't load that pack. Yours: "+strings.Join(packNames(m.Author.ID), ", "))
			return
		}
		palette = own
	}

	_, role := roleOf(m.Author.ID)
	size, sizeErr := parseSize(m.Content, role.MaxSide)
	if sizeErr != nil {
		reply(s, m, sizeErr.Error())
		return
	}

	mu.Lock()
	if time.Since(lastUse[m.Author.ID]) < role.Cooldown() {
		mu.Unlock()
		return
	}
	lastUse[m.Author.ID] = time.Now()
	mu.Unlock()

	slots <- struct{}{} // wait for a free slot
	defer func() { <-slots }()

	start := time.Now()
	_ = s.ChannelTyping(m.ChannelID)

	data, err := download(url)
	var result []byte
	if err == nil {
		dir := filepath.Join("outputs", m.Author.ID)
		if err = os.MkdirAll(dir, 0o700); err == nil {
			result, err = makePixelArt(data, filepath.Join(dir, m.ID+".json"), palette, size)
		}
	}

	stored := 0
	if err == nil {
		stored = len(result)
	}
	if logErr := logUsage(m, err == nil, len(data), stored, time.Since(start)); logErr != nil {
		log.Println("stats:", logErr)
	}

	reply := &discordgo.MessageSend{Reference: m.Reference()}
	if err != nil {
		log.Println("convert:", err)
		reply.Content = "Sorry, I couldn't convert that image."
	} else {
		reply.Files = []*discordgo.File{{Name: "pixelart.json", ContentType: "application/json", Reader: bytes.NewReader(result)}}
	}
	if err := deliver(s, m, reply); err != nil {
		log.Println("send:", err)
		if len(reply.Files) > 0 { // most likely too big for Discord
			_ = deliver(s, m, &discordgo.MessageSend{Content: "I made the file but couldn't upload it. It may be too big."})
		}
	}
}

func main() {
	// Build blocks.json from the textures the first time.
	if _, err := os.Stat(blockDB); errors.Is(err, fs.ErrNotExist) {
		jh.Map_textures_to_json()
	}
	raw, err := os.ReadFile(blockDB)
	if err != nil {
		log.Fatal(err)
	}
	if err := json.Unmarshal(raw, &blocks); err != nil {
		log.Fatal("blocks.json: ", err)
	}
	if len(blocks) == 0 {
		log.Fatal("blocks.json is empty")
	}
	cfg, isNew, err := loadConfig()
	if err != nil {
		log.Fatal(err)
	}
	ownerID = cfg.OwnerID
	loadBans()
	initRoles()
	s, err := discordgo.New("Bot " + cfg.Token)
	if err != nil {
		log.Fatal(err)
	}
	s.Identify.Intents = discordgo.IntentGuildMessages | discordgo.IntentMessageContent
	s.AddHandler(onMessage)
	if err := s.Open(); err != nil {
		log.Fatal("login failed (check the token and Message Content Intent; delete config.json to re-enter): ", err)
	}
	defer s.Close()
	if isNew { // save only after a successful login
		if err := saveConfig(cfg); err != nil {
			log.Println("couldn't save config:", err)
		}
	}
	log.Println("running, Ctrl+C to stop")

	go runConsole(s)

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
}
