package readme

import (
	"bufio"
	"bytes"
	"image"
	"image/gif"
	"image/png"
	"io"
	"slices"
)

func renderGIF(data []byte, width int, animate bool) preview {
	frames, complete := decodeGIF(data, animate)
	if frames == nil {
		return preview{}
	}
	if animate && complete && len(frames.Image) > 1 {
		if animation := animateGIF(frames, width, data); animation.grid != "" {
			return animation
		}
	}
	poster := gifPoster(frames)
	if len(poster) == 0 {
		return preview{}
	}
	return renderStill(poster, "png", width)
}

// A recording often starts on a blank prompt. Show the longest pause near
// the beginning, compositing the changes leading up to that frame.
func gifPoster(frames *gif.GIF) []byte {
	canvas := image.NewRGBA(image.Rect(0, 0, frames.Config.Width, frames.Config.Height))
	last := slices.Index(frames.Delay, slices.Max(frames.Delay))
	for i, frame := range frames.Image[:last+1] {
		dispose := drawGIFFrame(canvas, frame, frames.Disposal[i])
		if i != last {
			dispose()
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, canvas); err != nil {
		return nil
	}
	return out.Bytes()
}

// DecodeAll retains every frame. First bound both the frame count and the
// total decoded pixels by reading one frame at a time with the global palette.
func decodeGIF(data []byte, animate bool) (*gif.GIF, bool) {
	limit, remaining := 64, maxPixels
	if animate {
		limit, remaining = 240, maxAnimationPixels
	}
	r := bytes.NewReader(data)
	cfg, err := gif.DecodeConfig(r)
	if err != nil || cfg.Height <= 0 || cfg.Width <= 0 || cfg.Width > maxPixels/cfg.Height {
		return nil, false
	}
	header := data[:len(data)-r.Len()]
	offset := len(header)
	for range limit {
		tail := bytes.NewReader(data[offset:])
		reader := bufio.NewReader(io.MultiReader(bytes.NewReader(header), tail))
		frame, decodeErr := gif.Decode(reader)
		if decodeErr != nil {
			break
		}
		remaining -= frame.Bounds().Dx() * frame.Bounds().Dy()
		end := len(data) - tail.Len() - reader.Buffered()
		if remaining < 0 || end <= offset {
			break
		}
		offset = end
	}
	// Complete the bounded prefix with a GIF trailer. Never loop a truncated clip.
	frames, err := gif.DecodeAll(io.MultiReader(bytes.NewReader(data[:offset]), bytes.NewReader([]byte{';'})))
	if err != nil {
		return nil, false
	}
	return frames, hasGIFTrailer(data[offset:])
}

// Metadata may follow the final frame. Skip length-prefixed extension blocks
// without treating the contents of a comment as an image or a trailer.
func hasGIFTrailer(tail []byte) bool {
	for len(tail) >= 2 && tail[0] == '!' {
		tail = tail[2:]
		for len(tail) > 0 && tail[0] != 0 {
			size := 1 + int(tail[0])
			if size > len(tail) {
				return false
			}
			tail = tail[size:]
		}
		if len(tail) == 0 {
			return false
		}
		tail = tail[1:]
	}
	return len(tail) > 0 && tail[0] == ';'
}
