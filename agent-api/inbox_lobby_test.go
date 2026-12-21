package main

import (
	"testing"

	"terminal-lobby/inboxwire"
)

// The lobby's bell panel reaches this socket through tmux-api as the person
// (research R12) and names itself tool "lobby" (data-model).
func TestInboxLobbyTool(t *testing.T) {
	eachStore(t, func(t *testing.T, r *inboxRig) {
		t.Run("lobby.open-in-panel: a read from the panel records the lobby as the reading tool", func(t *testing.T) {
			q := r.as("wizard").mustSend("emo", "Does tv still use the old stream host?")
			got, code, ref := r.as("emo").read([]int64{q.Message}, inboxwire.ToolLobby, "")
			if ref != nil {
				t.Fatalf("%d %+v", code, ref)
			}
			if rd := got.Messages[0].Read; rd == nil || !rd.First || rd.Tool != inboxwire.ToolLobby || rd.Session != "" {
				t.Fatalf("read %+v", rd)
			}
		})
		t.Run("lobby.reply-as-person, loop.person-is-terminal: a reply typed in the panel is the person's, hop 1", func(t *testing.T) {
			q := r.as("wizard").mustSend("emo", "question") // hop 1
			agent := r.as("emo").mustReply(q.Message, "agent answer", false)
			if agent.Hop != 2 {
				t.Fatalf("agent hop %d", agent.Hop)
			}
			res, code, ref := r.as("wizard").reply(inboxwire.ReplyRequest{Message: agent.Message, Text: "yes, still the old host", Person: true, Tool: inboxwire.ToolLobby})
			if ref != nil {
				t.Fatalf("%d %+v", code, ref)
			}
			if res.Hop != 1 {
				t.Fatalf("the panel's reply has hop %d, want 1", res.Hop)
			}
			got, _, _ := r.as("emo").read([]int64{res.Message}, inboxwire.ToolClaude, "")
			// The read names the panel as where it was typed, so the CLI's
			// trust header can say "typed by them in the lobby".
			if m := got.Messages[0]; m.Sender != "wizard" || !m.ByPerson || m.Hop != 1 || m.SenderTool != inboxwire.ToolLobby {
				t.Fatalf("%+v", m)
			}
		})
	})
}
