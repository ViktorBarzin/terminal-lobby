// Package inboxwire holds the rules agent-api and tl-inbox share for agent messages (specs/001-agent-inbox, ADR-0051): the socket request and result shapes, the header agent-api puts on every delivered message, the signed reply token inside it, and the peer-credential read that names a socket caller's OS user. Nothing here talks to T3 or stores a conversation.
package inboxwire
