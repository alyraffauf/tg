package cli

import (
	"encoding/base64"
	"fmt"
	"hash/fnv"
	"strings"
)

const (
	kittyPlaceholderRune = '\U0010EEEE'
	kittyDiacritic0      = '\u0305'
	kittyDiacritic1      = '\u030D'
	kittyChunkSize       = 4096
)

// supportsKittyGraphics reports whether the current terminal advertises support
// for the Kitty graphics protocol with Unicode placeholders (U=1).
func supportsKittyGraphics() bool {
	if tmux, ok := lookupEnv("TMUX"); ok && tmux != "" {
		return false
	}
	if termName, ok := lookupEnv("TERM"); ok {
		switch strings.TrimSpace(termName) {
		case "xterm-kitty", "xterm-ghostty":
			return true
		}
	}
	if prog, ok := lookupEnv("TERM_PROGRAM"); ok {
		switch strings.TrimSpace(prog) {
		case "ghostty", "rex":
			return true
		}
	}
	return false
}

// kittyImageID deterministically maps key to a 24-bit non-zero Kitty image ID
// so it can be encoded as an RGB foreground color on Unicode placeholder cells.
func kittyImageID(key string) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	id := h.Sum32() & 0x00ffffff
	if id == 0 {
		return 1
	}
	return id
}

// kittyPlaceholder returns a 2-column, 1-row Kitty Unicode placeholder whose
// 24-bit RGB foreground color encodes id.
func kittyPlaceholder(id uint32) string {
	r := (id >> 16) & 0xff
	g := (id >> 8) & 0xff
	b := id & 0xff
	return fmt.Sprintf(
		"\x1b[38;2;%d;%d;%dm%c%c%c%c%c%c\x1b[39m",
		r, g, b,
		kittyPlaceholderRune, kittyDiacritic0, kittyDiacritic0,
		kittyPlaceholderRune, kittyDiacritic0, kittyDiacritic1,
	)
}

// kittyTransmit formats the chunked Kitty APC graphics transmission sequences
// for a PNG avatar bound to a 2x1 virtual Unicode placeholder.
func kittyTransmit(id uint32, png []byte) string {
	encoded := base64.StdEncoding.EncodeToString(png)
	var out strings.Builder
	for offset := 0; offset < len(encoded); offset += kittyChunkSize {
		end := min(offset+kittyChunkSize, len(encoded))
		more := 0
		if end < len(encoded) {
			more = 1
		}
		if offset == 0 {
			fmt.Fprintf(&out, "\x1b_Ga=T,U=1,f=100,i=%d,c=2,r=1,q=2,m=%d;%s\x1b\\", id, more, encoded[offset:end])
		} else {
			fmt.Fprintf(&out, "\x1b_Gm=%d;%s\x1b\\", more, encoded[offset:end])
		}
	}
	return out.String()
}
