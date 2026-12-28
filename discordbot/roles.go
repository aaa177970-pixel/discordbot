package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
)

const (
	rolesFile   = "roles.json"
	defaultRole = "default"
)

type Role struct {
	CooldownSeconds int `json:"cooldown_seconds"`
	MaxTexturePacks int `json:"max_texturepacks"`
	MaxSide         int `json:"max_side"` // longest side of the art, in blocks
}

func (r Role) Cooldown() time.Duration { return time.Duration(r.CooldownSeconds) * time.Second }

type RoleDB struct {
	Roles map[string]Role   `json:"roles"`
	Users map[string]string `json:"users"` // user ID -> role name
}

var roleMu sync.Mutex

func builtinRoles() RoleDB {
	return RoleDB{
		Roles: map[string]Role{
			defaultRole: {CooldownSeconds: 10, MaxTexturePacks: 2, MaxSide: 128},
			"vip":       {CooldownSeconds: 5, MaxTexturePacks: 5, MaxSide: 256},
			"admin":     {CooldownSeconds: 0, MaxTexturePacks: 50, MaxSide: 384},
		},
		Users: map[string]string{},
	}
}

// readRoles must be called with roleMu held.
func readRoles() (RoleDB, error) {
	raw, err := os.ReadFile(rolesFile)
	if errors.Is(err, fs.ErrNotExist) {
		return builtinRoles(), nil
	}
	var db RoleDB
	if err == nil {
		err = json.Unmarshal(raw, &db)
	}
	if db.Users == nil {
		db.Users = map[string]string{}
	}
	return db, err
}

func writeRoles(db RoleDB) error {
	raw, err := json.MarshalIndent(db, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(rolesFile, raw, 0o600)
}

// initRoles creates roles.json on the first start so you can edit it.
func initRoles() {
	roleMu.Lock()
	defer roleMu.Unlock()
	db, err := readRoles()
	if err != nil {
		log.Fatal("roles.json: ", err)
	}
	if _, err := os.Stat(rolesFile); errors.Is(err, fs.ErrNotExist) {
		if err := writeRoles(db); err != nil {
			log.Fatal("roles.json: ", err)
		}
	}
}

// roleOf reads the file every time, so your edits apply without a restart.
func roleOf(userID string) (string, Role) {
	roleMu.Lock()
	defer roleMu.Unlock()

	db, err := readRoles()
	if err != nil {
		log.Println("roles.json:", err)
		db = builtinRoles()
	}
	name := db.Users[userID]
	role, ok := db.Roles[name]
	if !ok {
		name = defaultRole
		if role, ok = db.Roles[name]; !ok {
			role = builtinRoles().Roles[defaultRole]
		}
	}
	if role.MaxSide < 1 {
		role.MaxSide = builtinRoles().Roles[defaultRole].MaxSide
	}
	return name, role
}

// roleCommand handles "role add <userID> <role>" and "role remove <userID>".
func roleCommand(args []string) error {
	usage := errors.New("use: role add <userID> <role> | role remove <userID>")
	if len(args) < 2 || strings.Trim(args[1], "0123456789") != "" {
		return usage
	}

	roleMu.Lock()
	defer roleMu.Unlock()
	db, err := readRoles()
	if err != nil {
		return err // don't overwrite a broken file
	}

	switch {
	case args[0] == "add" && len(args) == 3:
		if _, ok := db.Roles[args[2]]; !ok {
			return fmt.Errorf("no role %q in roles.json", args[2])
		}
		db.Users[args[1]] = args[2]
	case args[0] == "remove" && len(args) == 2:
		delete(db.Users, args[1])
	default:
		return usage
	}
	if err := writeRoles(db); err != nil {
		return err
	}
	fmt.Println("roles updated")
	return nil
}

func sendRole(s *discordgo.Session, m *discordgo.MessageCreate) {
	name, r := roleOf(m.Author.ID)
	reply(s, m, fmt.Sprintf("Your role: %s\nCooldown: %d s\nTexture packs: %d of %d used\nMax image size: %d blocks on the longest side",
		name, r.CooldownSeconds, len(packNames(m.Author.ID)), r.MaxTexturePacks, r.MaxSide))
}
