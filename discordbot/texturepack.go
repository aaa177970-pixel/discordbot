package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"

	ih "discordbot/generator/image_handling"
)

const (
	maxPack     = 100 << 20 // zip download
	maxTexture  = 4 << 20   // one PNG, unpacked
	maxPixels   = 4_000_000 // one PNG
	maxTextures = 5000
)

var (
	packMu       sync.Mutex
	errPackLimit = errors.New("texture pack limit reached")
	packClient   = &http.Client{Timeout: 2 * time.Minute}
	unsafeChars  = regexp.MustCompile(`[^A-Za-z0-9_-]+`)
)

func mapPack(s *discordgo.Session, m *discordgo.MessageCreate, original *discordgo.Message) {
	var pack *discordgo.MessageAttachment
	for _, a := range original.Attachments {
		if strings.EqualFold(path.Ext(a.Filename), ".zip") {
			pack = a
			break
		}
	}
	say := func(text string) { reply(s, m, text) }
	if pack == nil {
		say("Reply to a texture pack .zip to map it.")
		return
	}

	_, role := roleOf(m.Author.ID)

	mu.Lock()
	if time.Since(lastUse[m.Author.ID]) < role.Cooldown() {
		mu.Unlock()
		return
	}
	lastUse[m.Author.ID] = time.Now()
	mu.Unlock()

	slots <- struct{}{}
	defer func() { <-slots }()

	start := time.Now()
	_ = s.ChannelTyping(m.ChannelID)

	name := safeName(strings.TrimSuffix(pack.Filename, path.Ext(pack.Filename)))
	if name == "" {
		name = "pack"
	}

	count, in, out, err := savePack(pack.URL, filepath.Join("outputs", m.Author.ID, "texturepacks", name+".json"), role.MaxTexturePacks)
	if logErr := logUsage(m, err == nil, in, out, time.Since(start)); logErr != nil {
		log.Println("stats:", logErr)
	}
	if err != nil {
		log.Println("map:", err)
		if errors.Is(err, errPackLimit) {
			say(fmt.Sprintf("Your role allows %d texture packs and you've reached that.", role.MaxTexturePacks))
			return
		}
		say("Sorry, I couldn't map that texture pack.")
		return
	}
	say(fmt.Sprintf("Mapped %d block textures and saved them as %s.", count, name))
}

// savePack downloads the zip and writes the average colour of each block texture.
func savePack(url, dest string, limit int) (count, in, out int, err error) {
	tmp, err := os.CreateTemp("", "pack-*.zip")
	if err != nil {
		return
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()

	res, err := packClient.Get(url)
	if err != nil {
		return
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		err = errors.New("download failed: " + res.Status)
		return
	}
	n, err := io.Copy(tmp, io.LimitReader(res.Body, maxPack+1))
	in = int(n)
	if err != nil {
		return
	}
	if n > maxPack {
		err = errors.New("pack is over 100 MB")
		return
	}
	zr, err := zip.NewReader(tmp, n)
	if err != nil {
		return
	}

	blocks := map[string][]uint64{}
	for _, f := range zr.File {
		dir, file := path.Split(f.Name)
		isBlock := strings.HasSuffix(dir, "assets/minecraft/textures/block/") ||
			strings.HasSuffix(dir, "assets/minecraft/textures/blocks/") // old packs
		if !isBlock || !strings.EqualFold(path.Ext(file), ".png") {
			continue
		}
		if len(blocks) >= maxTextures {
			break
		}
		if color, ok := averageEntry(f); ok {
			blocks[strings.TrimSuffix(file, path.Ext(file))] = color
		}
	}
	if len(blocks) == 0 {
		err = errors.New("no block textures found")
		return
	}

	raw, err := json.MarshalIndent(blocks, "", "  ")
	if err != nil {
		return
	}
	if err = os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return
	}
	packMu.Lock() // so two uploads at once can't both take the last slot
	defer packMu.Unlock()
	if _, statErr := os.Stat(dest); errors.Is(statErr, fs.ErrNotExist) { // replacing a pack is fine
		if saved, _ := filepath.Glob(filepath.Join(filepath.Dir(dest), "*.json")); len(saved) >= limit {
			err = errPackLimit
			return
		}
	}
	if err = os.WriteFile(dest, raw, 0o600); err != nil {
		return
	}
	return len(blocks), in, len(raw), nil
}

// averageEntry checks a PNG first, because Average_pixel_color_image
// calls log.Fatal on a bad file, which would stop the whole bot.
func averageEntry(f *zip.File) ([]uint64, bool) {
	rc, err := f.Open()
	if err != nil {
		return nil, false
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, maxTexture+1))
	if err != nil || len(data) > maxTexture {
		return nil, false
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxPixels/cfg.Height {
		return nil, false
	}
	if _, err := png.Decode(bytes.NewReader(data)); err != nil {
		return nil, false
	}

	// Our own temp name: names inside the zip are never used as paths.
	tmp, err := os.CreateTemp("", "texture-*.png")
	if err != nil {
		return nil, false
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if closeErr := tmp.Close(); err != nil || closeErr != nil {
		return nil, false
	}
	r, g, b := ih.Average_pixel_color_image(tmp.Name())
	return []uint64{r, g, b}, true
}
