package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
)

// hasWord reports whether the message contains the word as a command.
func hasWord(content, command string) bool {
	for _, word := range strings.Fields(content) {
		if strings.EqualFold(word, command) {
			return true
		}
	}
	return false
}

// safeName keeps pack names safe to use as file names.
func safeName(name string) string {
	name = strings.Trim(unsafeChars.ReplaceAllString(name, "_"), "_")
	return name[:min(len(name), 50)]
}

// textureName returns the pack asked for with texture:name.
func textureName(content string) (string, bool) {
	for _, word := range strings.Fields(content) {
		if key, value, found := strings.Cut(word, ":"); found && strings.EqualFold(key, "texture") {
			return safeName(value), true
		}
	}
	return "", false
}

func packNames(userID string) []string {
	files, _ := filepath.Glob(filepath.Join("outputs", userID, "texturepacks", "*.json"))
	for i, f := range files {
		files[i] = strings.TrimSuffix(filepath.Base(f), ".json")
	}
	return files
}

// loadPack reads one of the person's own mapped texture packs.
func loadPack(userID, name string) (map[string][]uint64, error) {
	if name == "" {
		return nil, errors.New("no pack name")
	}
	raw, err := os.ReadFile(filepath.Join("outputs", userID, "texturepacks", name+".json"))
	if err != nil {
		return nil, err
	}
	var palette map[string][]uint64
	if err := json.Unmarshal(raw, &palette); err != nil {
		return nil, err
	}
	if len(palette) == 0 {
		return nil, errors.New("pack is empty")
	}
	return palette, nil
}

func reply(s *discordgo.Session, m *discordgo.MessageCreate, text string) {
	if err := deliver(s, m, &discordgo.MessageSend{Content: text}); err != nil {
		log.Println("send:", err)
	}
}

func readStats(userID string) (*UserStats, error) {
	mu.Lock()
	defer mu.Unlock()

	raw, err := os.ReadFile(dbFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	db := map[string]*UserStats{}
	err = json.Unmarshal(raw, &db)
	return db[userID], err
}

func sendStats(s *discordgo.Session, m *discordgo.MessageCreate) {
	key := "stats:" + m.Author.ID // separate cooldown from conversions
	_, role := roleOf(m.Author.ID)
	mu.Lock()
	tooSoon := time.Since(lastUse[key]) < role.Cooldown()
	if !tooSoon {
		lastUse[key] = time.Now()
	}
	mu.Unlock()
	if tooSoon {
		return
	}

	u, err := readStats(m.Author.ID)
	if err != nil {
		log.Println("stats:", err)
		reply(s, m, "Sorry, I couldn't read your stats.")
		return
	}
	if u == nil {
		reply(s, m, "You haven't used the bot yet.")
		return
	}

	packs := "none"
	if names := packNames(m.Author.ID); len(names) > 0 {
		packs = strings.Join(names, ", ")
	}
	text := fmt.Sprintf("Uses: %d (%d failed)\nFirst used: %s\nLast used: %s\n"+
		"Downloaded: %.2f MB\nStored: %.2f MB\nProcessing time: %.1f s\nTexture packs: %s",
		u.Uses, u.Failures,
		u.FirstUsed.Format("2006-01-02"), u.LastUsed.Format("2006-01-02"),
		float64(u.BytesDownloaded)/(1<<20), float64(u.BytesStored)/(1<<20),
		u.Seconds, packs)
	reply(s, m, text[:min(len(text), 2000)])
}
