// Package inboxwire holds what the lobby shares with the agent-inbox service's socket (viktor/agent-inbox, specs/001-agent-inbox/contracts/inbox-socket.md; ADR-0001 there): the socket path, the request, result and refusal shapes, their limits, and the peer-credential read. tmux-api's bell is its consumer here. Nothing here stores a message.
package inboxwire
