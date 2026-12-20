package sessionio

import (
	"bytes"
	"encoding/base64"
)

// narrationHead is how much of a signature names its block's kind: the kind
// sits in the first 30 bytes (40 characters) on Claude Code 2.1.353.
const narrationHead = 64

// isNarration reports whether a thinking block is narration: a short note
// Opus 5.5 writes to the reader between calls, in the reader's language. The
// transcript stores it as a thinking block, and only its signature tells it
// apart: the signature's protobuf head names the kind, "narration" or
// "thinking". Measured 2026-12-20 on 2.1.353: 39 of 39 narration signatures
// in one session also carried Claude Code's own staysIfReplyIsCut mark, and
// no thinking one did. The mod forwards the signature but not that mark, so
// the signature is what both paths read. A signature in another layout reads
// as a thought, which is how every block drew before.
func isNarration(signature string) bool {
	head := signature
	if len(head) > narrationHead {
		head = head[:narrationHead]
	}
	head = head[:len(head)/4*4]
	raw, err := base64.StdEncoding.DecodeString(head)
	return err == nil && bytes.Contains(raw, []byte("narration"))
}
