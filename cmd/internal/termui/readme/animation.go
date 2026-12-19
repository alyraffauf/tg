package readme

import (
	"fmt"
	"hash/fnv"
	"image"
	"image/draw"
	"image/gif"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/kitty"
)

const (
	maxAnimationPixels = 16_000_000
	maxAnimationBytes  = 8 << 20
)

// Kitty owns the playback clock. Encode the entire clip before writing anything
// so we can fall back to a still if the deltas exceed the transfer budget.
func animateGIF(frames *gif.GIF, width int, data []byte) preview {
	h := fnv.New32a()
	_, _ = h.Write(data)
	id := max(1, int(h.Sum32()&0xffffff))
	canvas := image.NewRGBA(image.Rect(0, 0, frames.Config.Width, frames.Config.Height))
	cols, rows := animationSize(canvas.Bounds(), width)
	var out strings.Builder
	remaining := maxAnimationPixels
	dirty := canvas.Bounds()
	for i, frame := range frames.Image {
		dirty = dirty.Union(frame.Bounds())
		remaining -= dirty.Dx() * dirty.Dy()
		if remaining < 0 || dirty.Empty() {
			return preview{}
		}
		dispose := drawGIFFrame(canvas, frame, frames.Disposal[i])
		opts := kitty.Options{ID: id, Quiet: 2, Format: kitty.PNG, Transmission: kitty.Direct, Chunk: true}
		delay := frameDelay(frames.Delay[i])
		if i == 0 {
			opts.Action, opts.VirtualPlacement = kitty.TransmitAndPut, true
			opts.Columns, opts.Rows = cols, rows
		} else {
			// With a=f, c selects the previous 1-based frame and X=1
			// replaces pixels (including any cleared by GIF disposal).
			opts.Action, opts.Columns, opts.OffsetX = kitty.Frame, i, 1
			opts.X, opts.Y, opts.Z = dirty.Min.X, dirty.Min.Y, delay
		}
		if err := kitty.EncodeGraphics(&out, canvas.SubImage(dirty), &opts); err != nil || out.Len() > maxAnimationBytes {
			return preview{}
		}
		if i == 0 {
			out.WriteString(ansi.KittyGraphics(nil, "a=a", "q=2", fmt.Sprintf("i=%d", id), "r=1", fmt.Sprintf("z=%d", delay)))
		}
		dirty = dispose()
	}
	out.WriteString(ansi.KittyGraphics(nil, "a=a", "q=2", fmt.Sprintf("i=%d", id), "s=3", fmt.Sprintf("v=%d", kittyLoops(frames.LoopCount))))
	if out.Len() > maxAnimationBytes {
		return preview{}
	}
	return preview{commands: []string{out.String()}, grid: animationGrid(id, cols, rows)}
}

// A zero or one centisecond GIF delay conventionally means 100ms.
func frameDelay(delay int) int {
	if delay < 2 {
		return 100
	}
	return delay * 10
}

// GIF counts repeats after the first play (-1 means play once). Kitty
// counts plays plus one, with 1 reserved for infinite playback.
func kittyLoops(repeats int) int {
	switch repeats {
	case -1:
		return 2
	case 0:
		return 1
	default:
		return repeats + 2
	}
}

// The returned function prepares the canvas for the next frame and reports
// any region that has to be sent again even if the next frame misses it.
func drawGIFFrame(canvas *image.RGBA, frame *image.Paletted, disposal byte) func() image.Rectangle {
	rect := frame.Bounds()
	var saved *image.RGBA
	if disposal == gif.DisposalPrevious {
		saved = image.NewRGBA(rect)
		draw.Draw(saved, rect, canvas, rect.Min, draw.Src)
	}
	draw.Draw(canvas, rect, frame, rect.Min, draw.Over)
	return func() image.Rectangle {
		switch disposal {
		case gif.DisposalPrevious:
			draw.Draw(canvas, rect, saved, rect.Min, draw.Src)
		case gif.DisposalBackground:
			draw.Draw(canvas, rect, image.Transparent, image.Point{}, draw.Src)
		default:
			return image.Rectangle{}
		}
		return rect
	}
}

// Match Glamour's image box and approximate 2:1 cell aspect ratio while
// keeping the original pixel coordinates for the frame updates.
func animationSize(bounds image.Rectangle, width int) (int, int) {
	cols := min(bounds.Dx(), width-4, maxColumns)
	rows := max(1, (bounds.Dy()*cols/bounds.Dx()+1)/2)
	if rows > maxRows {
		return max(1, cols*maxRows/rows), maxRows
	}
	return cols, rows
}

func animationGrid(id, cols, rows int) string {
	var grid strings.Builder
	cells := strings.Repeat(string(kitty.Placeholder), cols-1)
	for row := range rows {
		if row > 0 {
			grid.WriteByte('\n')
		}
		fmt.Fprintf(&grid, "\x1b[38;2;%d;%d;%dm%c%c%s\x1b[39m", id>>16, (id>>8)&255, id&255, kitty.Placeholder, kitty.Diacritic(row), cells)
	}
	return grid.String()
}
