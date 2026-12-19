package welcomecard

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"math"
	"sort"
	"strings"

	"github.com/fogleman/gg"
	xdraw "golang.org/x/image/draw"
)

func studioImage(raw []byte) (image.Image, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || int64(cfg.Width)*int64(cfg.Height) > 24000000 {
		return nil, fmt.Errorf("use an image up to 24 megapixels")
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("couldn't decode this image")
	}
	return img, nil
}

// StudioPhoto renders captions using bundled fonts. No user text enters a shell or filter graph.
func StudioPhoto(effect string, raw, other []byte, text, themeMode string) ([]byte, string, error) {
	img, err := studioImage(raw)
	if err != nil {
		return nil, "", err
	}
	fs, err := defaultFontSet()
	if err != nil {
		return nil, "", err
	}
	bg, ink, accent, _, light := resolvePalette(themeMode, Theme{})
	b := img.Bounds()
	scale := math.Min(1600/float64(max(b.Dx(), b.Dy())), math.Max(1, 800/float64(b.Dx())))
	w, h := max(1, int(float64(b.Dx())*scale)), max(1, int(float64(b.Dy())*scale))
	var caption string
	if effect == "collage" {
		second, err := studioImage(other)
		if err != nil {
			return nil, "", err
		}
		canvas := image.NewRGBA(image.Rect(0, 0, 1600, 810))
		xdraw.Draw(canvas, canvas.Bounds(), image.NewUniform(bg), image.Point{}, xdraw.Src)
		for i, src := range []image.Image{img, second} {
			x := 10 + i*795
			xdraw.CatmullRom.Scale(canvas, image.Rect(x, 10, x+785, 800), src, squareCenterCrop(src), xdraw.Over, nil)
		}
		out, _, _, _, err := encodeJPEGWithThumb(canvas)
		return out, "", err
	}
	if effect == "palette" {
		w, h = 1200, 760
	}
	canvas := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.Draw(canvas, canvas.Bounds(), image.White, image.Point{}, xdraw.Src)
	if effect == "palette" {
		xdraw.Draw(canvas, canvas.Bounds(), image.NewUniform(bg), image.Point{}, xdraw.Src)
		xdraw.CatmullRom.Scale(canvas, image.Rect(60, 155, 605, 700), img, squareCenterCrop(img), xdraw.Over, nil)
	} else {
		xdraw.CatmullRom.Scale(canvas, canvas.Bounds(), img, b, xdraw.Over, nil)
	}
	dc := gg.NewContextForRGBA(canvas)
	switch effect {
	case "palette":
		colors := dominantColors(img)
		if len(colors) == 0 {
			return nil, "", fmt.Errorf("use an image with visible colours")
		}
		drawFolioBar(dc, fs.monoBold, 60, 1140, 60, 105, "MEDIA STUDIO", accent, light, false, 1)
		dc.SetColor(ink)
		dc.SetFontFace(newFace(fs.sansBlack, 38))
		dc.DrawString("Colour palette", 665, 193)
		dc.SetFontFace(newFace(fs.monoBold, 28))
		for i, c := range colors {
			y := 235 + float64(i)*99
			dc.SetColor(c)
			dc.DrawRectangle(665, y, 260, 68)
			dc.Fill()
			hex := fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B)
			dc.SetColor(ink)
			dc.DrawString(hex, 971, y+44)
			caption += hex + "  "
		}
	case "watermark", "meme":
		text = strings.TrimSpace(text)
		if text == "" || len([]rune(text)) > 160 {
			return nil, "", fmt.Errorf("provide 1–160 characters of caption text")
		}
		if min(w, h) < 110 {
			return nil, "", fmt.Errorf("use a less extreme aspect ratio")
		}
		width, height := float64(w), float64(h)
		if effect == "watermark" {
			px := math.Min(width*0.042, height*0.12)
			lines, _ := fitLines(dc, fs.sansBold, text, width*.8, px, px*.65, 1)
			tw, _ := dc.MeasureString(lines[0])
			dc.SetRGBA(0, 0, 0, .57)
			dc.DrawRoundedRectangle(width-tw-px*1.7, height-2.4*px, tw+px*1.2, 1.9*px, px*.4)
			dc.Fill()
			dc.SetRGB(1, 1, 1)
			dc.DrawString(lines[0], width-tw-1.1*px, height-1.1*px)
		} else {
			top, bottom, _ := strings.Cut(text, "|")
			if strings.TrimSpace(top+bottom) == "" {
				return nil, "", fmt.Errorf("provide a top or bottom caption")
			}
			for i, label := range []string{top, bottom} {
				px := math.Min(width*.076, height*.12)
				lines, size := fitLines(dc, fs.sansBlack, strings.ToUpper(label), width*.92, px, px*.65, 2)
				for j, line := range lines {
					y := size * (1.25 + float64(j)*1.14)
					if i == 1 {
						y = height - size*(.48+float64(len(lines)-1-j)*1.14)
					}
					dc.SetRGB(0, 0, 0)
					for k := range 12 {
						a := float64(k) * math.Pi / 6
						dc.DrawStringAnchored(line, width/2+math.Cos(a)*size*.055, y+math.Sin(a)*size*.055, .5, 0)
					}
					dc.SetRGB(1, 1, 1)
					dc.DrawStringAnchored(line, width/2, y, .5, 0)
				}
			}
		}
	default:
		return nil, "", fmt.Errorf("unknown photo tool")
	}
	out, _, _, _, err := encodeJPEGWithThumb(canvas)
	return out, strings.TrimSpace(caption), err
}

func dominantColors(img image.Image) []color.RGBA {
	type bin struct{ r, g, b, n int }
	var bins [512]bin
	bounds := img.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y += max(1, bounds.Dy()/160) {
		for x := bounds.Min.X; x < bounds.Max.X; x += max(1, bounds.Dx()/160) {
			r, g, b, a := img.At(x, y).RGBA()
			if a < 32768 {
				continue
			}
			v := &bins[(r>>13)*64+(g>>13)*8+(b>>13)]
			v.r += int(r >> 8)
			v.g += int(g >> 8)
			v.b += int(b >> 8)
			v.n++
		}
	}
	sort.SliceStable(bins[:], func(i, j int) bool { return bins[i].n > bins[j].n })
	var out []color.RGBA
	for _, v := range bins[:5] {
		if v.n == 0 {
			break
		}
		out = append(out, color.RGBA{uint8(v.r / v.n), uint8(v.g / v.n), uint8(v.b / v.n), 255})
	}
	return out
}
