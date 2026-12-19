package readme

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi/kitty"
)

func TestReadmeImageFallback(t *testing.T) {
	var markdown strings.Builder
	markdown.WriteString("~~~md\n![skip](code.png)\n~~~\n\n")
	for _, name := range []string{"https://example.org/tracker.png", "//example.org/tracker.png", "file:///a.jpg", "/a.gif", "../a.png", "%2e%2e/a.png", "a%5cb.jpg", "a%00b.png", "icon.svg", "missing.png", "broken.png"} {
		markdown.WriteString("![alt](" + name + ")\n\n")
	}
	body := markdown.String()
	var calls []string
	source, images := Prepare(body, 80, true, func(name string) ([]byte, error) {
		calls = append(calls, name)
		if name == "missing.png" {
			return nil, errors.New("missing")
		}
		return []byte("not a PNG"), nil
	})
	if source != body || len(images) != 0 || strings.Join(calls, ",") != "missing.png,broken.png" {
		t.Fatalf("unexpected image requests %v or changed fallback", calls)
	}
}

func TestPrepareLimitsImageRequests(t *testing.T) {
	body := strings.Repeat("![alt](readme.gif)\n\n", 5)
	for _, tc := range []struct {
		source string
		want   int
	}{{body, 4}, {"TGIMG0\n\n" + body, 0}} {
		calls := 0
		got, images := Prepare(tc.source, 80, true, func(string) ([]byte, error) {
			calls++
			return nil, errors.New("missing image")
		})
		if got != tc.source || len(images) != 0 || calls != tc.want {
			t.Errorf("expected unchanged text and %d requests, got %d", tc.want, calls)
		}
	}
}

func TestGIFPreviewLimits(t *testing.T) {
	data := testGIF(t, 2, 0)
	large := make([]byte, (4<<20)+1)
	copy(large, data)
	// Logical screen dimensions are little-endian, immediately after GIF89a.
	copy(data[6:], []byte{0xff, 0xff, 0xff, 0xff})
	for _, input := range [][]byte{large, data} {
		if img := renderImage(input, 80, true); img.grid != "" || len(img.commands) != 0 {
			t.Error("oversize GIF rendered")
		}
	}
}

func TestGIFPosterCompositesLongestPause(t *testing.T) {
	palette := color.Palette{color.Black, color.White}
	first := image.NewPaletted(image.Rect(0, 0, 3, 1), palette)
	first.SetColorIndex(0, 0, 1)
	next := image.NewPaletted(image.Rect(2, 0, 3, 1), palette)
	next.SetColorIndex(2, 0, 1)
	var data bytes.Buffer
	if err := gif.EncodeAll(&data, &gif.GIF{Image: []*image.Paletted{first, next, first}, Delay: []int{5, 100, 1}}); err != nil {
		t.Fatal(err)
	}
	frames, complete := decodeGIF(data.Bytes(), false)
	if !complete || frames == nil {
		t.Fatal("GIF did not decode")
	}
	poster, err := png.Decode(bytes.NewReader(gifPoster(frames)))
	if err != nil {
		t.Fatal(err)
	}
	for x, want := range []uint32{65535, 0, 65535} {
		got, _, _, _ := poster.At(x, 0).RGBA()
		if got != want {
			t.Errorf("pixel %d = %d, want %d", x, got, want)
		}
	}
}

func testGIF(t *testing.T, count, repeats int) []byte {
	t.Helper()
	palette := color.Palette{color.Black, color.White}
	full := image.NewPaletted(image.Rect(0, 0, 6, 4), palette)
	delta := image.NewPaletted(image.Rect(2, 1, 3, 2), palette)
	delta.SetColorIndex(2, 1, 1)
	g := &gif.GIF{Image: []*image.Paletted{full}, Delay: []int{8}, LoopCount: repeats}
	for i := 1; i < count; i++ {
		g.Image = append(g.Image, delta)
		g.Delay = append(g.Delay, 25)
	}
	var data bytes.Buffer
	if err := gif.EncodeAll(&data, g); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestGIFAnimation(t *testing.T) {
	for _, tc := range []struct {
		repeats int
		control string
	}{
		{-1, "s=3,v=2"}, {0, "s=3,v=1"}, {2, "s=3,v=4"},
	} {
		img := renderImage(testGIF(t, 2, tc.repeats), 80, true)
		wire := strings.Join(img.commands, "")
		for _, want := range []string{"U=1,c=6,r=2,a=T", "r=1,z=80", "x=2,y=1,z=250,X=1,c=1,a=f", tc.control} {
			if !strings.Contains(wire, want) {
				t.Errorf("missing %q in %q", want, wire)
			}
		}
		if strings.Count(img.grid, string(kitty.Placeholder)) != 12 || strings.Count(wire, "q=2") != 4 {
			t.Fatalf("unexpected placement or missing quiet mode: %q %q", img.grid, wire)
		}
	}
}

func TestGIFTrailingExtension(t *testing.T) {
	data := testGIF(t, 2, 0)
	for _, tc := range []struct {
		tail     string
		animated bool
	}{
		{"!\xfe\x02hi\x00;", true},
		{"!\xfe\x02hi\x00!\xff\x0bXMP DataXMP\x01x\x00;", true},
		{"!\xfe\x06hi;", false},
		{"!\xfe\x02hi\x00", false},
	} {
		img := renderImage(append(data[:len(data)-1], tc.tail...), 80, true)
		wire := strings.Join(img.commands, "")
		if img.grid == "" || strings.Contains(wire, "a=f") != tc.animated || strings.Contains(wire, "a=a") != tc.animated {
			t.Errorf("incorrect playback for trailer %q", tc.tail)
		}
	}
}

func TestGIFStillFallback(t *testing.T) {
	for _, tc := range []struct {
		count   int
		animate bool
	}{
		{1, true}, {3, false}, {241, true},
	} {
		img := renderImage(testGIF(t, tc.count, 0), 80, tc.animate)
		wire := strings.Join(img.commands, "")
		if !strings.ContainsRune(img.grid, kitty.Placeholder) || strings.Contains(wire, "a=f") || strings.Contains(wire, "a=a") {
			t.Fatalf("frames=%d, animate=%v: expected a still image, got %q", tc.count, tc.animate, wire)
		}
	}
}

func TestGIFFrameDisposal(t *testing.T) {
	rect := image.Rect(2, 1, 3, 2)
	palette := color.Palette{color.White}
	for _, tc := range []struct {
		disposal byte
		want     color.RGBA
	}{
		{gif.DisposalPrevious, color.RGBA{R: 255, A: 255}},
		{gif.DisposalBackground, color.RGBA{}},
	} {
		canvas := image.NewRGBA(image.Rect(0, 0, 6, 4))
		canvas.SetRGBA(2, 1, color.RGBA{R: 255, A: 255})
		restore := drawGIFFrame(canvas, image.NewPaletted(rect, palette), tc.disposal)
		if canvas.RGBAAt(2, 1).G != 255 {
			t.Fatal("missing frame")
		}
		if restore() != rect || canvas.RGBAAt(2, 1) != tc.want {
			t.Fatalf("incorrect disposal for %d", tc.disposal)
		}
	}
}
