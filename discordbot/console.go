package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"strings"
	"sync"

	"github.com/bwmarrin/discordgo"
)

const banFile = "banned.json"

var (
	banMu  sync.RWMutex
	banned = map[string]bool{}
)

func loadBans() {
	raw, err := os.ReadFile(banFile)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err == nil {
		err = json.Unmarshal(raw, &banned)
	}
	if err != nil {
		log.Fatal("banned.json: ", err) // don't start with the ban list missing
	}
}

func isBanned(userID string) bool {
	banMu.RLock()
	defer banMu.RUnlock()
	return banned[userID]
}

func setBan(userID string, ban bool) error {
	banMu.Lock()
	defer banMu.Unlock()
	if ban {
		banned[userID] = true
	} else {
		delete(banned, userID)
	}
	raw, err := json.MarshalIndent(banned, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(banFile, raw, 0o600)
}

// runConsole reads commands typed into the bot's window.
func runConsole(s *discordgo.Session) {
	const help = "commands: servers | leave <serverID> | ban <userID> | unban <userID> | bans | role add <userID> <role> | role remove <userID>"
	fmt.Println(help)

	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		args := strings.Fields(in.Text())
		if len(args) == 0 {
			continue
		}
		cmd, id := args[0], ""
		if len(args) == 2 {
			id = args[1]
		}
		validID := id != "" && strings.Trim(id, "0123456789") == ""

		var err error
		switch {
		case cmd == "servers":
			var guilds []*discordgo.UserGuild
			guilds, err = s.UserGuilds(200, "", "", false)
			for _, g := range guilds {
				fmt.Println(g.ID, g.Name)
			}
		case cmd == "role":
			err = roleCommand(args[1:])
		case cmd == "bans":
			banMu.RLock()
			for userID := range banned {
				fmt.Println(userID)
			}
			banMu.RUnlock()
		case cmd == "leave" && validID:
			if err = s.GuildLeave(id); err == nil {
				fmt.Println("left server", id)
			}
		case (cmd == "ban" || cmd == "unban") && validID:
			if err = setBan(id, cmd == "ban"); err == nil {
				fmt.Println(cmd+"ned", id)
			}
		default:
			fmt.Println(help)
		}
		if err != nil {
			fmt.Println("error:", err)
		}
	}
}
