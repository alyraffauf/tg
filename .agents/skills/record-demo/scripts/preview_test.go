package readme

import (
	"bytes"
	"image/gif"
	"os"
	"strings"
	"testing"
)

// Run through go test -overlay so the renderer itself decides whether the cut fits.
func TestRecordedDemo(t *testing.T) {
	data, err := os.ReadFile(os.Getenv("DEMO_GIF"))
	if err != nil {
		t.Fatal(err)
	}
	frames, err := gif.DecodeAll(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if len(frames.Image) < 2 || frames.LoopCount != 0 {
		t.Fatal("expected a looping recording")
	}
	for _, animate := range []bool{false, true} {
		_, images := Prepare("![tg](demo.gif)", 82, animate, func(string) ([]byte, error) { return data, nil })
		if len(images) != 1 {
			t.Fatal("missing README preview")
		}
		for _, image := range images {
			commands := strings.Join(image.commands, "")
			if strings.Contains(commands, "a=a") != animate {
				t.Fatalf("unexpected playback mode with animation enabled=%t. Check the GIF frame and byte budgets", animate)
			}
			if animate {
				if strings.Count(commands, "X=1,c=") != len(frames.Image)-1 {
					t.Fatal("missing animation frames")
				}
				if err := os.WriteFile(os.Getenv("DEMO_PLAYBACK"), []byte(commands+image.grid+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}
