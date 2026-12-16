package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/jpeg"
	"image/png"
	_ "image/png"
	"io"
	"math/bits"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waStatusAttributions"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// --- Pure-Go Lossless WebP (VP8L) Encoder (zero CGo / zero external dependency) ---

type vp8lBitWriter struct {
	buf    bytes.Buffer
	cur    byte
	bitPos uint
}

func (w *vp8lBitWriter) writeBits(val uint32, n uint) {
	for i := uint(0); i < n; i++ {
		if (val>>i)&1 != 0 {
			w.cur |= 1 << w.bitPos
		}
		w.bitPos++
		if w.bitPos == 8 {
			w.buf.WriteByte(w.cur)
			w.cur = 0
			w.bitPos = 0
		}
	}
}

func (w *vp8lBitWriter) flush() []byte {
	if w.bitPos > 0 {
		w.buf.WriteByte(w.cur)
		w.cur = 0
		w.bitPos = 0
	}
	return w.buf.Bytes()
}

func writeSimple1PrefixCode(w *vp8lBitWriter, sym uint32) {
	w.writeBits(1, 1) // is_simple = 1
	w.writeBits(0, 1) // num_symbols - 1 = 0
	if sym <= 1 {
		w.writeBits(0, 1) // is_first_8bits = 0
		w.writeBits(sym, 1)
	} else {
		w.writeBits(1, 1) // is_first_8bits = 1
		w.writeBits(sym, 8)
	}
}

func writeFixed8PrefixCode(w *vp8lBitWriter, alphabetSize, activeCount int) {
	w.writeBits(0, 1) // is_simple = 0
	// kCodeLengthCodeOrder = [17, 18, 0, 1, 2, 3, 4, 5, 16, 6, 7, 8, ...]
	// symbol 0 at index 2, symbol 8 at index 11 -> 12 lengths = 4 + 8
	w.writeBits(8, 4)
	for i := 0; i < 12; i++ {
		if i == 2 || i == 11 {
			w.writeBits(1, 3)
		} else {
			w.writeBits(0, 3)
		}
	}
	w.writeBits(0, 1) // use_max_symbol = 0
	for s := 0; s < alphabetSize; s++ {
		if s < activeCount {
			w.writeBits(1, 1) // length 8
		} else {
			w.writeBits(0, 1) // length 0
		}
	}
}

func encodeWebPLossless(img image.Image) []byte {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil
	}

	var bw vp8lBitWriter
	bw.writeBits(0, 1) // transform_present = 0
	bw.writeBits(0, 1) // color_cache_used = 0
	bw.writeBits(0, 1) // meta_prefix = 0

	writeFixed8PrefixCode(&bw, 280, 256) // Green + length
	writeFixed8PrefixCode(&bw, 256, 256) // Red
	writeFixed8PrefixCode(&bw, 256, 256) // Blue
	writeFixed8PrefixCode(&bw, 256, 256) // Alpha
	writeSimple1PrefixCode(&bw, 0)       // Distance

	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
			bw.writeBits(uint32(bits.Reverse8(c.G)), 8)
			bw.writeBits(uint32(bits.Reverse8(c.R)), 8)
			bw.writeBits(uint32(bits.Reverse8(c.B)), 8)
			bw.writeBits(uint32(bits.Reverse8(c.A)), 8)
		}
	}
	bitstream := bw.flush()

	var vp8l bytes.Buffer
	vp8l.WriteByte(0x2f)
	hdr := uint32(w-1) | (uint32(h-1) << 14) | (1 << 28)
	_ = binary.Write(&vp8l, binary.LittleEndian, hdr)
	vp8l.Write(bitstream)

	vp8lBytes := vp8l.Bytes()
	paddedLen := len(vp8lBytes)
	if paddedLen%2 == 1 {
		paddedLen++
	}

	var riff bytes.Buffer
	riff.WriteString("RIFF")
	_ = binary.Write(&riff, binary.LittleEndian, uint32(4+8+paddedLen))
	riff.WriteString("WEBP")
	riff.WriteString("VP8L")
	_ = binary.Write(&riff, binary.LittleEndian, uint32(len(vp8lBytes)))
	riff.Write(vp8lBytes)
	if len(vp8lBytes)%2 == 1 {
		riff.WriteByte(0)
	}
	return riff.Bytes()
}

func encodeImageToStickerWebP(img image.Image) ([]byte, error) {
	// Coba cwebp / ffmpeg jika ada di VPS untuk ukuran paling kecil, jika tidak pakai pure-Go VP8L
	if bin, err := exec.LookPath("cwebp"); err == nil {
		var pngBuf bytes.Buffer
		if png.Encode(&pngBuf, img) == nil {
			tmpDir, err := os.MkdirTemp("", "gowabot-webp-*")
			if err == nil {
				defer os.RemoveAll(tmpDir)
				inPath := filepath.Join(tmpDir, "in.png")
				outPath := filepath.Join(tmpDir, "out.webp")
				if os.WriteFile(inPath, pngBuf.Bytes(), 0o600) == nil {
					if exec.Command(bin, "-q", "85", inPath, "-o", outPath).Run() == nil {
						if out, err := os.ReadFile(outPath); err == nil && len(out) > 0 {
							return out, nil
						}
					}
				}
			}
		}
	}
	webpBytes := encodeWebPLossless(img)
	if len(webpBytes) == 0 {
		return nil, fmt.Errorf("gagal encode WebP")
	}
	return webpBytes, nil
}

// --- Built-in 5x7 Pixel Font for /brat and /s top|bottom text ---

var font5x7 = map[rune][7]uint8{
	' ': {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
	'!': {0x04, 0x04, 0x04, 0x04, 0x04, 0x00, 0x04},
	'"': {0x0A, 0x0A, 0x0A, 0x00, 0x00, 0x00, 0x00},
	'#': {0x0A, 0x1F, 0x0A, 0x0A, 0x1F, 0x0A, 0x00},
	'$': {0x04, 0x0F, 0x14, 0x0E, 0x05, 0x1E, 0x04},
	'%': {0x18, 0x19, 0x02, 0x04, 0x08, 0x13, 0x03},
	'&': {0x08, 0x14, 0x14, 0x08, 0x15, 0x12, 0x0D},
	'\'': {0x04, 0x04, 0x08, 0x00, 0x00, 0x00, 0x00},
	'(': {0x02, 0x04, 0x08, 0x08, 0x08, 0x04, 0x02},
	')': {0x08, 0x04, 0x02, 0x02, 0x02, 0x04, 0x08},
	'*': {0x00, 0x0A, 0x04, 0x1F, 0x04, 0x0A, 0x00},
	'+': {0x00, 0x04, 0x04, 0x1F, 0x04, 0x04, 0x00},
	',': {0x00, 0x00, 0x00, 0x00, 0x04, 0x04, 0x08},
	'-': {0x00, 0x00, 0x00, 0x1F, 0x00, 0x00, 0x00},
	'.': {0x00, 0x00, 0x00, 0x00, 0x00, 0x0C, 0x0C},
	'/': {0x01, 0x02, 0x02, 0x04, 0x08, 0x08, 0x10},
	'0': {0x0E, 0x11, 0x13, 0x15, 0x19, 0x11, 0x0E},
	'1': {0x04, 0x0C, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'2': {0x0E, 0x11, 0x01, 0x02, 0x04, 0x08, 0x1F},
	'3': {0x1F, 0x02, 0x04, 0x02, 0x01, 0x11, 0x0E},
	'4': {0x02, 0x06, 0x0A, 0x12, 0x1F, 0x02, 0x02},
	'5': {0x1F, 0x10, 0x1E, 0x01, 0x01, 0x11, 0x0E},
	'6': {0x06, 0x08, 0x10, 0x1E, 0x11, 0x11, 0x0E},
	'7': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x08, 0x08},
	'8': {0x0E, 0x11, 0x11, 0x0E, 0x11, 0x11, 0x0E},
	'9': {0x0E, 0x11, 0x11, 0x0F, 0x01, 0x02, 0x0C},
	':': {0x00, 0x0C, 0x0C, 0x00, 0x0C, 0x0C, 0x00},
	'?': {0x0E, 0x11, 0x01, 0x02, 0x04, 0x00, 0x04},
	'@': {0x0E, 0x11, 0x17, 0x15, 0x17, 0x10, 0x0E},
	'A': {0x0E, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'B': {0x1E, 0x11, 0x11, 0x1E, 0x11, 0x11, 0x1E},
	'C': {0x0E, 0x11, 0x10, 0x10, 0x10, 0x11, 0x0E},
	'D': {0x1E, 0x11, 0x11, 0x11, 0x11, 0x11, 0x1E},
	'E': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x1F},
	'F': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x10},
	'G': {0x0E, 0x11, 0x10, 0x17, 0x11, 0x11, 0x0F},
	'H': {0x11, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'I': {0x0E, 0x04, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'J': {0x07, 0x02, 0x02, 0x02, 0x02, 0x12, 0x0C},
	'K': {0x11, 0x12, 0x14, 0x18, 0x14, 0x12, 0x11},
	'L': {0x10, 0x10, 0x10, 0x10, 0x10, 0x10, 0x1F},
	'M': {0x11, 0x1B, 0x15, 0x15, 0x11, 0x11, 0x11},
	'N': {0x11, 0x19, 0x15, 0x13, 0x11, 0x11, 0x11},
	'O': {0x0E, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E},
	'P': {0x1E, 0x11, 0x11, 0x1E, 0x10, 0x10, 0x10},
	'Q': {0x0E, 0x11, 0x11, 0x11, 0x15, 0x12, 0x0D},
	'R': {0x1E, 0x11, 0x11, 0x1E, 0x14, 0x12, 0x11},
	'S': {0x0F, 0x10, 0x10, 0x0E, 0x01, 0x01, 0x1E},
	'T': {0x1F, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04},
	'U': {0x11, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E},
	'V': {0x11, 0x11, 0x11, 0x11, 0x11, 0x0A, 0x04},
	'W': {0x11, 0x11, 0x11, 0x15, 0x15, 0x1B, 0x11},
	'X': {0x11, 0x11, 0x0A, 0x04, 0x0A, 0x11, 0x11},
	'Y': {0x11, 0x11, 0x0A, 0x04, 0x04, 0x04, 0x04},
	'Z': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x10, 0x1F},
}

func drawBitmapText(dst *image.NRGBA, text string, cx, cy, scale int, fg, outline color.NRGBA) {
	upper := strings.ToUpper(text)
	charW := 6 * scale
	totalW := len([]rune(upper))*charW - scale
	startX := cx - totalW/2

	drawPass := func(ox, oy int, col color.NRGBA) {
		x := startX + ox
		for _, r := range upper {
			g, ok := font5x7[r]
			if !ok {
				g = font5x7[' ']
			}
			for row := 0; row < 7; row++ {
				bitsRow := g[row]
				for colIdx := 0; colIdx < 5; colIdx++ {
					if (bitsRow>>(4-colIdx))&1 != 0 {
						for dy := 0; dy < scale; dy++ {
							for dx := 0; dx < scale; dx++ {
								px := x + colIdx*scale + dx
								py := cy + oy + row*scale + dy
								if px >= 0 && px < dst.Bounds().Dx() && py >= 0 && py < dst.Bounds().Dy() {
									dst.SetNRGBA(px, py, col)
								}
							}
						}
					}
				}
			}
			x += charW
		}
	}

	if outline.A > 0 {
		off := max(2, scale/2)
		for dy := -off; dy <= off; dy += off {
			for dx := -off; dx <= off; dx += off {
				if dx != 0 || dy != 0 {
					drawPass(dx, dy, outline)
				}
			}
		}
	}
	drawPass(0, 0, fg)
}

func wrapLines(text string, maxChars int) []string {
	words := strings.Fields(text)
	if len(words) == 0 {
		return nil
	}
	var lines []string
	cur := ""
	for _, w := range words {
		if cur == "" {
			cur = w
		} else if len(cur)+1+len(w) <= maxChars {
			cur += " " + w
		} else {
			lines = append(lines, cur)
			cur = w
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines
}

func resizeBilinear(src image.Image, newW, newH int) *image.NRGBA {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, newW, newH))
	if sw <= 0 || sh <= 0 || newW <= 0 || newH <= 0 {
		return dst
	}
	for y := 0; y < newH; y++ {
		fy := (float64(y)+0.5)*float64(sh)/float64(newH) - 0.5
		if fy < 0 {
			fy = 0
		}
		y0 := int(fy)
		y1 := y0 + 1
		if y1 >= sh {
			y1 = sh - 1
		}
		wy := fy - float64(y0)
		for x := 0; x < newW; x++ {
			fx := (float64(x)+0.5)*float64(sw)/float64(newW) - 0.5
			if fx < 0 {
				fx = 0
			}
			x0 := int(fx)
			x1 := x0 + 1
			if x1 >= sw {
				x1 = sw - 1
			}
			wx := fx - float64(x0)

			c00 := color.NRGBAModel.Convert(src.At(sb.Min.X+x0, sb.Min.Y+y0)).(color.NRGBA)
			c10 := color.NRGBAModel.Convert(src.At(sb.Min.X+x1, sb.Min.Y+y0)).(color.NRGBA)
			c01 := color.NRGBAModel.Convert(src.At(sb.Min.X+x0, sb.Min.Y+y1)).(color.NRGBA)
			c11 := color.NRGBAModel.Convert(src.At(sb.Min.X+x1, sb.Min.Y+y1)).(color.NRGBA)

			interp := func(a, b, c, d uint8) uint8 {
				v := (1-wx)*(1-wy)*float64(a) + wx*(1-wy)*float64(b) + (1-wx)*wy*float64(c) + wx*wy*float64(d)
				if v < 0 {
					return 0
				}
				if v > 255 {
					return 255
				}
				return uint8(v + 0.5)
			}
			dst.SetNRGBA(x, y, color.NRGBA{
				R: interp(c00.R, c10.R, c01.R, c11.R),
				G: interp(c00.G, c10.G, c01.G, c11.G),
				B: interp(c00.B, c10.B, c01.B, c11.B),
				A: interp(c00.A, c10.A, c01.A, c11.A),
			})
		}
	}
	return dst
}

// --- /brat ---

func handleBratCommand(ctx context.Context, evt *events.Message, args []string) {
	text := strings.TrimSpace(strings.Join(args, " "))
	if text == "" {
		replyQuote(evt, "❌ Masukkan teks.\nContoh: `/brat aku keren`")
		return
	}
	reactMsg(evt, "⏳")

	const size = 512
	canvas := image.NewNRGBA(image.Rect(0, 0, size, size))
	draw.Draw(canvas, canvas.Bounds(), &image.Uniform{C: color.NRGBA{255, 255, 255, 255}}, image.Point{}, draw.Src)

	scale := 10
	maxChars := 12
	if len([]rune(text)) > 24 {
		scale = 7
		maxChars = 17
	}
	if len([]rune(text)) > 60 {
		scale = 5
		maxChars = 22
	}
	lines := wrapLines(text, maxChars)
	lineH := 9 * scale
	startY := (size - len(lines)*lineH) / 2
	if startY < 16 {
		startY = 16
	}
	for i, line := range lines {
		drawBitmapText(canvas, line, size/2, startY+i*lineH, scale, color.NRGBA{10, 10, 10, 255}, color.NRGBA{})
	}

	webpBytes, err := encodeImageToStickerWebP(canvas)
	if err != nil {
		replyQuote(evt, "❌ Gagal membuat stiker brat: "+err.Error())
		return
	}
	if err := sendStickerMessage(ctx, evt.Info.Chat, webpBytes, evt); err != nil {
		replyQuote(evt, "❌ Gagal mengirim stiker brat: "+err.Error())
		return
	}
	reactMsg(evt, "✅")
}

// --- /s (Sticker Gambar & Video opsional via ffmpeg) ---

func handleStickerCommand(ctx context.Context, evt *events.Message, args []string) {
	rawArgs := strings.TrimSpace(strings.Join(args, " "))
	var topText, bottomText string
	if rawArgs != "" {
		if strings.Contains(rawArgs, "|") {
			parts := strings.SplitN(rawArgs, "|", 2)
			topText = strings.TrimSpace(parts[0])
			bottomText = strings.TrimSpace(parts[1])
		} else {
			bottomText = rawArgs
		}
	}

	imgMsg, vidMsg, _ := findTargetMedia(evt.Message, false)
	if imgMsg == nil && vidMsg == nil {
		replyQuote(evt, "❌ Kirim atau reply foto/video dengan caption `/s` (opsional: `/s atas | bawah`).")
		return
	}
	reactMsg(evt, "⏳")

	if imgMsg != nil {
		data, err := client.Download(ctx, imgMsg)
		if err != nil {
			replyQuote(evt, "❌ Gagal mengunduh gambar: "+err.Error())
			return
		}
		src, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			replyQuote(evt, "❌ Format gambar tidak didukung.")
			return
		}
		sb := src.Bounds()
		sw, sh := sb.Dx(), sb.Dy()
		const target = 512
		nw, nh := target, target
		if sw > sh {
			nh = max(1, sh*target/sw)
		} else if sh > sw {
			nw = max(1, sw*target/sh)
		}
		resized := resizeBilinear(src, nw, nh)
		canvas := image.NewNRGBA(image.Rect(0, 0, target, target))
		ox := (target - nw) / 2
		oy := (target - nh) / 2
		draw.Draw(canvas, image.Rect(ox, oy, ox+nw, oy+nh), resized, image.Point{}, draw.Src)

		if topText != "" {
			lines := wrapLines(topText, 16)
			for i, l := range lines {
				drawBitmapText(canvas, l, target/2, 18+i*48, 5, color.NRGBA{255, 255, 255, 255}, color.NRGBA{0, 0, 0, 255})
			}
		}
		if bottomText != "" {
			lines := wrapLines(bottomText, 16)
			startY := target - 18 - len(lines)*48
			for i, l := range lines {
				drawBitmapText(canvas, l, target/2, startY+i*48, 5, color.NRGBA{255, 255, 255, 255}, color.NRGBA{0, 0, 0, 255})
			}
		}

		webpBytes, err := encodeImageToStickerWebP(canvas)
		if err != nil {
			replyQuote(evt, "❌ Gagal membuat stiker: "+err.Error())
			return
		}
		if err := sendStickerMessage(ctx, evt.Info.Chat, webpBytes, evt); err != nil {
			replyQuote(evt, "❌ Gagal mengirim stiker: "+err.Error())
			return
		}
		reactMsg(evt, "✅")
		return
	}

	// Video sticker via ffmpeg jika tersedia
	ffmpegBin, err := exec.LookPath("ffmpeg")
	if err != nil {
		replyQuote(evt, "❌ Stiker video membutuhkan `ffmpeg` terpasang di VPS.")
		return
	}
	vidData, err := client.Download(ctx, vidMsg)
	if err != nil {
		replyQuote(evt, "❌ Gagal mengunduh video: "+err.Error())
		return
	}
	tmpDir, err := os.MkdirTemp("", "gowabot-vidstk-*")
	if err != nil {
		replyQuote(evt, "❌ Gagal membuat direktori sementara.")
		return
	}
	defer os.RemoveAll(tmpDir)
	inPath := filepath.Join(tmpDir, "in.mp4")
	outPath := filepath.Join(tmpDir, "out.webp")
	_ = os.WriteFile(inPath, vidData, 0o600)

	cmd := exec.Command(ffmpegBin, "-y", "-i", inPath, "-t", "8", "-vf", "scale=512:512:force_original_aspect_ratio=decrease,fps=15,pad=512:512:(ow-iw)/2:(oh-ih)/2:color=0x00000000", "-vcodec", "libwebp", "-lossless", "0", "-compression_level", "4", "-q:v", "60", "-loop", "0", "-an", outPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		replyQuote(evt, fmt.Sprintf("❌ Gagal konversi video ke stiker: %v\n%s", err, string(out)))
		return
	}
	webpBytes, err := os.ReadFile(outPath)
	if err != nil || len(webpBytes) == 0 {
		replyQuote(evt, "❌ Output stiker video kosong.")
		return
	}
	if err := sendAnimatedStickerMessage(ctx, evt.Info.Chat, webpBytes, evt); err != nil {
		replyQuote(evt, "❌ Gagal mengirim stiker video: "+err.Error())
		return
	}
	reactMsg(evt, "✅")
}

// --- /hd [2x|4x] ---

var (
	reIloveToken  = regexp.MustCompile(`"token"\s*:\s*"([^"]+)"`)
	reIloveTask   = regexp.MustCompile(`taskId\s*=\s*'([^']+)'`)
	reIloveServer = regexp.MustCompile(`server\s*=\s*'([^']+)'`)
)

func handleHDCommand(ctx context.Context, evt *events.Message, args []string) {
	scale := 2
	if len(args) > 0 && strings.Contains(strings.ToLower(args[0]), "4") {
		scale = 4
	}
	imgMsg, _, _ := findTargetMedia(evt.Message, false)
	if imgMsg == nil {
		replyQuote(evt, "❌ Kirim atau reply gambar dengan `/hd` atau `/hd 4x`.")
		return
	}
	reactMsg(evt, "⏳")

	rawBytes, err := client.Download(ctx, imgMsg)
	if err != nil {
		replyQuote(evt, "❌ Gagal mengunduh gambar: "+err.Error())
		return
	}

	outBytes, mimeType, err := upscaleViaIloveImg(rawBytes, scale)
	if err != nil {
		// Fallback pure-Go bilinear upscale
		src, _, decErr := image.Decode(bytes.NewReader(rawBytes))
		if decErr != nil {
			replyQuote(evt, "❌ Gagal memproses gambar HD: "+err.Error())
			return
		}
		sb := src.Bounds()
		nw, nh := min(sb.Dx()*scale, 4096), min(sb.Dy()*scale, 4096)
		up := resizeBilinear(src, nw, nh)
		var buf bytes.Buffer
		_ = jpeg.Encode(&buf, up, &jpeg.Options{Quality: 92})
		outBytes = buf.Bytes()
		mimeType = "image/jpeg"
	}

	if err := sendImageMessage(ctx, evt.Info.Chat, outBytes, mimeType, fmt.Sprintf("✨ HD %dx", scale), evt); err != nil {
		replyQuote(evt, "❌ Gagal mengirim hasil HD: "+err.Error())
		return
	}
	reactMsg(evt, "✅")
}

func upscaleViaIloveImg(imgBytes []byte, scale int) ([]byte, string, error) {
	req, _ := http.NewRequest(http.MethodGet, "https://www.iloveimg.com/upscale-image", nil)
	req.Header.Set("User-Agent", dlUserAgent)
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	pageBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	page := string(pageBytes)

	tokM := reIloveToken.FindStringSubmatch(page)
	taskM := reIloveTask.FindStringSubmatch(page)
	srvM := reIloveServer.FindStringSubmatch(page)
	if len(tokM) < 2 || len(taskM) < 2 || len(srvM) < 2 {
		return nil, "", fmt.Errorf("sesi iloveimg tidak ditemukan")
	}
	token, taskID, server := tokM[1], taskM[1], srvM[1]
	base := "https://" + server + ".iloveimg.com"

	// Upload
	var upBuf bytes.Buffer
	mw := multipart.NewWriter(&upBuf)
	_ = mw.WriteField("name", "image.jpg")
	_ = mw.WriteField("chunk", "0")
	_ = mw.WriteField("chunks", "1")
	_ = mw.WriteField("task", taskID)
	_ = mw.WriteField("preview", "1")
	_ = mw.WriteField("v", "web.0")
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", `form-data; name="file"; filename="image.jpg"`)
	h.Set("Content-Type", "image/jpeg")
	pw, _ := mw.CreatePart(h)
	_, _ = pw.Write(imgBytes)
	_ = mw.Close()

	upReq, _ := http.NewRequest(http.MethodPost, base+"/v1/upload", &upBuf)
	upReq.Header.Set("Authorization", "Bearer "+token)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upReq.Header.Set("Origin", "https://www.iloveimg.com")
	upReq.Header.Set("Referer", "https://www.iloveimg.com/")
	upReq.Header.Set("User-Agent", dlUserAgent)
	upResp, err := httpClient.Do(upReq)
	if err != nil {
		return nil, "", err
	}
	defer upResp.Body.Close()
	upBody, _ := io.ReadAll(io.LimitReader(upResp.Body, 1024*1024))
	var upRes struct {
		ServerFilename string `json:"server_filename"`
	}
	if json.Unmarshal(upBody, &upRes) != nil || upRes.ServerFilename == "" {
		return nil, "", fmt.Errorf("upload upscale gagal")
	}

	// Process
	var procBuf bytes.Buffer
	pmw := multipart.NewWriter(&procBuf)
	_ = pmw.WriteField("task", taskID)
	_ = pmw.WriteField("server_filename", upRes.ServerFilename)
	_ = pmw.WriteField("scale", strconv.Itoa(scale))
	_ = pmw.Close()

	procReq, _ := http.NewRequest(http.MethodPost, base+"/v1/upscale", &procBuf)
	procReq.Header.Set("Authorization", "Bearer "+token)
	procReq.Header.Set("Content-Type", pmw.FormDataContentType())
	procReq.Header.Set("Origin", "https://www.iloveimg.com")
	procReq.Header.Set("Referer", "https://www.iloveimg.com/")
	procReq.Header.Set("User-Agent", dlUserAgent)
	procResp, err := httpClient.Do(procReq)
	if err != nil {
		return nil, "", err
	}
	defer procResp.Body.Close()
	if procResp.StatusCode < 200 || procResp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("upscale HTTP %d", procResp.StatusCode)
	}
	outBytes, err := io.ReadAll(io.LimitReader(procResp.Body, maxImageBytes))
	if err != nil || len(outBytes) == 0 {
		return nil, "", fmt.Errorf("output upscale kosong")
	}
	mimeType := "image/jpeg"
	if len(outBytes) >= 4 && string(outBytes[:4]) == "\x89PNG" {
		mimeType = "image/png"
	}
	return outBytes, mimeType, nil
}

// --- /rvo (Read View Once) ---

func handleRVOCommand(ctx context.Context, evt *events.Message) {
	chatKey := evt.Info.Chat.String()
	imgMsg, vidMsg, audMsg := findTargetMedia(evt.Message, true)
	if imgMsg == nil && vidMsg == nil && audMsg == nil {
		if cached := getLastViewOnce(chatKey); cached != nil {
			imgMsg, vidMsg, audMsg = findTargetMedia(cached, true)
		}
	}
	if imgMsg == nil && vidMsg == nil && audMsg == nil {
		replyQuote(evt, "❌ Tidak ditemukan foto, video, atau voice note 1x lihat.\nReply pesan 1x lihat dengan `/rvo`.")
		return
	}
	reactMsg(evt, "⏳")

	switch {
	case imgMsg != nil:
		b, err := client.Download(ctx, imgMsg)
		if err != nil {
			replyQuote(evt, "❌ Gagal mengunduh foto 1x lihat: "+err.Error())
			return
		}
		cap := "🔓 *Foto 1x Lihat Terbuka*"
		if c := strings.TrimSpace(imgMsg.GetCaption()); c != "" {
			cap += "\n\n" + c
		}
		_ = sendImageMessage(ctx, evt.Info.Chat, b, imgMsg.GetMimetype(), cap, evt)
	case vidMsg != nil:
		b, err := client.Download(ctx, vidMsg)
		if err != nil {
			replyQuote(evt, "❌ Gagal mengunduh video 1x lihat: "+err.Error())
			return
		}
		cap := "🔓 *Video 1x Lihat Terbuka*"
		if c := strings.TrimSpace(vidMsg.GetCaption()); c != "" {
			cap += "\n\n" + c
		}
		_ = sendVideoMessage(ctx, evt.Info.Chat, b, vidMsg.GetMimetype(), cap, evt)
	case audMsg != nil:
		b, err := client.Download(ctx, audMsg)
		if err != nil {
			replyQuote(evt, "❌ Gagal mengunduh audio 1x lihat: "+err.Error())
			return
		}
		replyQuote(evt, "🔓 *Voice Note 1x Lihat Terbuka*")
		_ = sendAudioMessage(ctx, evt.Info.Chat, b, audMsg.GetMimetype(), audMsg.GetPTT(), evt)
	}
	reactMsg(evt, "✅")
}

// --- /swgc (Status WhatsApp Grup - Owner Only) ---

func handleSWGCCommand(ctx context.Context, evt *events.Message, args []string) {
	if !isSenderOwner(evt) {
		replyQuote(evt, "Perintah ini khusus untuk *Owner* bot.")
		return
	}

	targetJID := evt.Info.Chat
	textArgs := args
	if len(args) > 0 {
		if g := normalizeGroupID(args[0]); g != "" && (strings.Contains(args[0], "@g.us") || (len(args[0]) >= 12 && isAllDigits(args[0]))) {
			if parsed, err := types.ParseJID(g); err == nil {
				targetJID = parsed
				textArgs = args[1:]
			}
		}
	}
	if targetJID.Server != types.GroupServer {
		replyQuote(evt, "Jalankan `/swgc` di grup atau sertakan ID grup (`120363...@g.us`).")
		return
	}

	caption := strings.TrimSpace(strings.Join(textArgs, " "))
	imgMsg, vidMsg, audMsg := findTargetMedia(evt.Message, false)
	if imgMsg == nil && vidMsg == nil && audMsg == nil && caption == "" {
		replyQuote(evt, "Gunakan: `/swgc [id_grup] <teks>` atau reply/kirim media dengan `/swgc`.")
		return
	}
	reactMsg(evt, "⏳")

	var inner *waE2E.Message
	var sourceType waE2E.ContextInfo_StatusSourceType
	kindLabel := "Teks"

	switch {
	case imgMsg != nil:
		b, err := client.Download(ctx, imgMsg)
		if err != nil {
			replyQuote(evt, "❌ Gagal mengunduh gambar: "+err.Error())
			return
		}
		up, err := client.Upload(ctx, b, whatsmeow.MediaImage)
		if err != nil {
			replyQuote(evt, "❌ Gagal upload gambar: "+err.Error())
			return
		}
		sourceType = waE2E.ContextInfo_IMAGE
		kindLabel = "Gambar"
		inner = &waE2E.Message{
			ImageMessage: &waE2E.ImageMessage{
				URL:           ptr(up.URL),
				DirectPath:    ptr(up.DirectPath),
				MediaKey:      up.MediaKey,
				FileEncSHA256: up.FileEncSHA256,
				FileSHA256:    up.FileSHA256,
				FileLength:    ptr(up.FileLength),
				Mimetype:      ptr(orDefault(imgMsg.GetMimetype(), "image/jpeg")),
				Caption:       ptrIfNotEmpty(caption),
				ContextInfo:   groupStatusContextInfo(sourceType),
			},
		}
	case vidMsg != nil:
		b, err := client.Download(ctx, vidMsg)
		if err != nil {
			replyQuote(evt, "❌ Gagal mengunduh video: "+err.Error())
			return
		}
		up, err := client.Upload(ctx, b, whatsmeow.MediaVideo)
		if err != nil {
			replyQuote(evt, "❌ Gagal upload video: "+err.Error())
			return
		}
		sourceType = waE2E.ContextInfo_VIDEO
		kindLabel = "Video"
		inner = &waE2E.Message{
			VideoMessage: &waE2E.VideoMessage{
				URL:           ptr(up.URL),
				DirectPath:    ptr(up.DirectPath),
				MediaKey:      up.MediaKey,
				FileEncSHA256: up.FileEncSHA256,
				FileSHA256:    up.FileSHA256,
				FileLength:    ptr(up.FileLength),
				Mimetype:      ptr(orDefault(vidMsg.GetMimetype(), "video/mp4")),
				Caption:       ptrIfNotEmpty(caption),
				ContextInfo:   groupStatusContextInfo(sourceType),
			},
		}
	case audMsg != nil:
		b, err := client.Download(ctx, audMsg)
		if err != nil {
			replyQuote(evt, "❌ Gagal mengunduh audio: "+err.Error())
			return
		}
		up, err := client.Upload(ctx, b, whatsmeow.MediaAudio)
		if err != nil {
			replyQuote(evt, "❌ Gagal upload audio: "+err.Error())
			return
		}
		sourceType = waE2E.ContextInfo_AUDIO
		kindLabel = "Audio"
		inner = &waE2E.Message{
			AudioMessage: &waE2E.AudioMessage{
				URL:           ptr(up.URL),
				DirectPath:    ptr(up.DirectPath),
				MediaKey:      up.MediaKey,
				FileEncSHA256: up.FileEncSHA256,
				FileSHA256:    up.FileSHA256,
				FileLength:    ptr(up.FileLength),
				Mimetype:      ptr(orDefault(audMsg.GetMimetype(), "audio/ogg; codecs=opus")),
				PTT:           ptr(true),
				ContextInfo:   groupStatusContextInfo(sourceType),
			},
		}
	default:
		sourceType = waE2E.ContextInfo_TEXT
		inner = &waE2E.Message{
			ExtendedTextMessage: &waE2E.ExtendedTextMessage{
				Text:           ptr(caption),
				BackgroundArgb: ptr(uint32(0xFF1F2C34)),
				ContextInfo:    groupStatusContextInfo(sourceType),
			},
		}
	}

	secret := make([]byte, 32)
	_, _ = rand.Read(secret)
	wrapped := &waE2E.Message{
		MessageContextInfo: &waE2E.MessageContextInfo{
			MessageSecret: secret,
		},
		GroupStatusMessageV2: &waE2E.FutureProofMessage{
			Message: inner,
		},
	}

	if _, err := client.SendMessage(ctx, targetJID, wrapped); err != nil {
		replyQuote(evt, "❌ Gagal mengirim SW Grup: "+err.Error())
		return
	}
	if targetJID.String() != evt.Info.Chat.String() {
		replyQuote(evt, fmt.Sprintf("*SW GRUP TERKIRIM*\n────────────────\nTipe : %s\nTarget : `%s`", kindLabel, targetJID.String()))
	}
	reactMsg(evt, "✅")
}

func groupStatusContextInfo(srcType waE2E.ContextInfo_StatusSourceType) *waE2E.ContextInfo {
	t := waStatusAttributions.StatusAttribution_GROUP_STATUS
	return &waE2E.ContextInfo{
		IsGroupStatus:    ptr(true),
		StatusSourceType: &srcType,
		StatusAttributions: []*waStatusAttributions.StatusAttribution{
			{Type: &t},
		},
	}
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func ptrIfNotEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func orDefault(val, def string) string {
	if strings.TrimSpace(val) == "" {
		return def
	}
	return val
}
