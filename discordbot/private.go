package main

import (
	"bytes"
	"io"
	"log"
	"sync"

	"github.com/bwmarrin/discordgo"
)

var (
	threadMu sync.Mutex
	threads  = map[string]string{} // channel ID + user ID -> thread ID
)

// deliver sends the bot's response: as a reply in the channel, or in a
// private thread if the message contains the word "private".
func deliver(s *discordgo.Session, m *discordgo.MessageCreate, msg *discordgo.MessageSend) error {
	if !hasWord(m.Content, "private") {
		msg.Reference = m.Reference()
		_, err := s.ChannelMessageSendComplex(m.ChannelID, msg)
		return err
	}
	msg.Reference = nil // a thread can't reply to a message in its parent

	err := sendToThread(s, m, msg)
	if err != nil {
		// Never fall back to posting the content publicly.
		log.Println("private thread:", err)
		_, _ = s.ChannelMessageSendReply(m.ChannelID,
			"I couldn't send that privately, so I haven't posted it.", m.Reference())
		return nil
	}
	return nil
}

func sendToThread(s *discordgo.Session, m *discordgo.MessageCreate, msg *discordgo.MessageSend) error {
	threadMu.Lock()
	defer threadMu.Unlock()

	// Keep the file bytes, in case the first attempt has to be repeated.
	var files [][]byte
	for _, f := range msg.Files {
		data, err := io.ReadAll(f.Reader)
		if err != nil {
			return err
		}
		files = append(files, data)
	}
	send := func(threadID string) error {
		for i, data := range files {
			msg.Files[i].Reader = bytes.NewReader(data)
		}
		if err := s.ThreadMemberAdd(threadID, m.Author.ID); err != nil {
			return err
		}
		_, err := s.ChannelMessageSendComplex(threadID, msg)
		return err
	}

	key := m.ChannelID + ":" + m.Author.ID
	if id, ok := threads[key]; ok && send(id) == nil {
		return nil // reused their earlier thread
	}
	thread, err := s.ThreadStartComplex(m.ChannelID, &discordgo.ThreadStart{
		Name:                "pixel art - " + m.Author.Username,
		Type:                discordgo.ChannelTypeGuildPrivateThread,
		AutoArchiveDuration: 1440,
	})
	if err != nil {
		return err
	}
	threads[key] = thread.ID
	return send(thread.ID)
}
