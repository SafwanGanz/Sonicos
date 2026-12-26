package welcomecard

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"

	"github.com/SafwanGanz/Sonicos/assets"
	"github.com/fogleman/gg"
	"github.com/golang/freetype/truetype"
	xdraw "golang.org/x/image/draw"
)

const (
	banCheckCardWidth  = 1200
	banCheckCardHeight = 384
	banCheckCardScale  = 2
)

type banCheckCardFonts struct {
	regular  *truetype.Font
	medium   *truetype.Font
	semiBold *truetype.Font
	bold     *truetype.Font
	extra    *truetype.Font
}

var (
	banCheckCardFontsOnce sync.Once
	banCheckFonts         *banCheckCardFonts
	banCheckFontsErr      error
	banCheckLogoOnce      sync.Once
	banCheckLogo          image.Image
	banCheckLogoErr       error
	banCheckBaseOnce      sync.Once
	banCheckBase          *image.RGBA
	banCheckBaseErr       error
)

// GenerateBanCheckCardJPEG renders the WhatsApp status card and its thumbnail.
func GenerateBanCheckCardJPEG(number, status string, checkedAt time.Time) ([]byte, []byte, int, int, error) {
	fonts, err := loadBanCheckCardFonts()
	if err != nil {
		return nil, nil, 0, 0, err
	}
	location, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		return nil, nil, 0, 0, fmt.Errorf("load Asia/Kolkata timezone: %w", err)
	}
	banCheckBaseOnce.Do(func() {
		banCheckBase, banCheckBaseErr = buildBanCheckCardBase()
	})
	if banCheckBaseErr != nil {
		return nil, nil, 0, 0, banCheckBaseErr
	}

	canvas := image.NewRGBA(banCheckBase.Bounds())
	draw.Draw(canvas, canvas.Bounds(), banCheckBase, image.Point{}, draw.Src)
	dc := gg.NewContextForImage(canvas)

	statusKey := banCheckStatusKey(status)
	statusText := map[string]string{
		"ACTIVE":  "Account is Alive",
		"BANNED":  "Account Banned",
		"UNKNOWN": "Status Unknown",
	}[statusKey]
	statusColor := map[string]color.Color{
		"ACTIVE":  color.NRGBA{R: 60, G: 232, B: 124, A: 255},
		"BANNED":  color.NRGBA{R: 246, G: 45, B: 66, A: 255},
		"UNKNOWN": color.NRGBA{R: 251, G: 191, B: 36, A: 255},
	}[statusKey]

	textX := 400 * banCheckCardScale
	textMax := 760 * banCheckCardScale
	drawBanCheckText(dc, fonts, formatBanCheckCardPhone(number), textX, 130*banCheckCardScale, 55, 600, color.NRGBA{R: 250, G: 250, B: 252, A: 255}, textMax, 24)
	drawBanCheckText(dc, fonts, statusText, textX, 216*banCheckCardScale, 50, 700, statusColor, textMax, 24)

	if checkedAt.IsZero() {
		checkedAt = time.Now()
	}
	drawBanCheckClock(dc, 400*banCheckCardScale+23*banCheckCardScale, 293*banCheckCardScale, 46*banCheckCardScale)
	drawBanCheckText(dc, fonts, formatBanCheckCardTime(checkedAt, location), 458*banCheckCardScale, 304*banCheckCardScale, 36, 500, color.NRGBA{R: 186, G: 187, B: 198, A: 255}, textMax-58*banCheckCardScale, 22)
	canvas = dc.Image().(*image.RGBA)

	maskDC := gg.NewContext(canvas.Bounds().Dx(), canvas.Bounds().Dy())
	maskDC.SetColor(color.White)
	maskDC.DrawRoundedRectangle(0, 0, float64(canvas.Bounds().Dx()), float64(canvas.Bounds().Dy()), 42*banCheckCardScale)
	maskDC.Fill()
	mask := maskDC.Image().(*image.RGBA)
	applyBanCheckCardMask(canvas, mask)

	dc.SetColor(color.NRGBA{R: 255, G: 255, B: 255, A: 26})
	dc.SetLineWidth(banCheckCardScale)
	dc.DrawRoundedRectangle(1, 1, float64(canvas.Bounds().Dx()-2), float64(canvas.Bounds().Dy()-2), 42*banCheckCardScale)
	dc.Stroke()

	out := image.NewRGBA(image.Rect(0, 0, banCheckCardWidth, banCheckCardHeight))
	xdraw.CatmullRom.Scale(out, out.Bounds(), canvas, canvas.Bounds(), xdraw.Src, nil)
	return encodeJPEGWithThumb(out)
}

func formatBanCheckCardTime(checkedAt time.Time, location *time.Location) string {
	return checkedAt.In(location).Format("Jan 02, 2006 • 15:04 MST")
}

func banCheckStatusKey(status string) string {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "BANNED":
		return "BANNED"
	case "ACTIVE", "NOT BANNED", "REGISTERED":
		return "ACTIVE"
	default:
		return "UNKNOWN"
	}
}

func loadBanCheckCardFonts() (*banCheckCardFonts, error) {
	banCheckCardFontsOnce.Do(func() {
		fonts := &banCheckCardFonts{}
		specs := []struct {
			data []byte
			name string
			dst  **truetype.Font
		}{
			{assets.InterRegular, "Inter regular", &fonts.regular},
			{assets.InterMedium, "Inter medium", &fonts.medium},
			{assets.InterSemiBold, "Inter semibold", &fonts.semiBold},
			{assets.InterBold, "Inter bold", &fonts.bold},
			{assets.InterExtraBold, "Inter extra bold", &fonts.extra},
		}
		for _, spec := range specs {
			parsed, err := truetype.Parse(spec.data)
			if err != nil {
				banCheckFontsErr = fmt.Errorf("parse %s font: %w", spec.name, err)
				return
			}
			*spec.dst = parsed
		}
		banCheckFonts = fonts
	})
	return banCheckFonts, banCheckFontsErr
}

func buildBanCheckCardBase() (*image.RGBA, error) {
	const width = banCheckCardWidth * banCheckCardScale
	const height = banCheckCardHeight * banCheckCardScale
	bg := image.NewRGBA(image.Rect(0, 0, width, height))
	tint := [3]float64{30, 150, 80}
	for y := 0; y < height; y++ {
		gy := float64(y) / float64(height-1)
		for x := 0; x < width; x++ {
			gx := float64(x) / float64(width-1)
			fall := math.Exp(-((gx-0.02)*(gx-0.02)/0.30 + (gy-0.02)*(gy-0.02)/0.55))
			vignette := 1 - 0.16*math.Min(1, ((gx-0.5)*(gx-0.5)+(gy-0.5)*(gy-0.5))*2.2)
			values := [3]float64{18*(1-gy) + 8*gy, 18*(1-gy) + 8*gy, 21*(1-gy) + 10*gy}
			for i := range values {
				values[i] = math.Max(0, math.Min(255, (values[i]+fall*0.065*tint[i])*vignette))
			}
			bg.SetRGBA(x, y, color.RGBA{R: uint8(values[0]), G: uint8(values[1]), B: uint8(values[2]), A: 255})
		}
	}

	dc := gg.NewContextForImage(bg)
	dc.SetColor(color.NRGBA{R: 52, G: 210, B: 100, A: 255})
	dc.DrawRectangle(0, 0, 22*banCheckCardScale, height)
	dc.Fill()

	watermarkSize := 310 * banCheckCardScale
	watermarkCenterX := 1200 * banCheckCardScale
	watermarkCenterY := 166 * banCheckCardScale
	dc.SetColor(color.NRGBA{R: 52, G: 210, B: 100, A: 22})
	dc.SetLineWidth(math.Max(4, float64(watermarkSize)*0.035))
	dc.DrawEllipse(float64(watermarkCenterX), float64(watermarkCenterY), float64(watermarkSize)*0.41, float64(watermarkSize)*0.41)
	dc.Stroke()
	dc.MoveTo(float64(watermarkCenterX-watermarkSize*39/100), float64(watermarkCenterY+watermarkSize*44/100))
	dc.LineTo(float64(watermarkCenterX-watermarkSize*29/100), float64(watermarkCenterY+watermarkSize*16/100))
	dc.LineTo(float64(watermarkCenterX-watermarkSize*10/100), float64(watermarkCenterY+watermarkSize*34/100))
	dc.ClosePath()
	dc.Fill()
	dc.SetLineWidth(math.Max(4, float64(watermarkSize)*0.035))
	dc.DrawArc(float64(watermarkCenterX), float64(watermarkCenterY), float64(watermarkSize)*0.23, 45*math.Pi/180, 220*math.Pi/180)
	dc.Stroke()

	logo, err := loadBanCheckCardLogo()
	if err != nil {
		return nil, err
	}
	logoSize := 192 * banCheckCardScale
	scaledLogo := image.NewRGBA(image.Rect(0, 0, logoSize, logoSize))
	xdraw.CatmullRom.Scale(scaledLogo, scaledLogo.Bounds(), logo, logo.Bounds(), xdraw.Src, nil)
	dc.DrawImageAnchored(scaledLogo, 171*banCheckCardScale, 167*banCheckCardScale, 0.5, 0.5)

	dc.SetColor(color.NRGBA{R: 255, G: 255, B: 255, A: 58})
	dc.SetLineWidth(3)
	dc.DrawLine(326*banCheckCardScale, 42*banCheckCardScale, 326*banCheckCardScale, 342*banCheckCardScale)
	dc.Stroke()
	return dc.Image().(*image.RGBA), nil
}

func loadBanCheckCardLogo() (image.Image, error) {
	banCheckLogoOnce.Do(func() {
		banCheckLogo, banCheckLogoErr = png.Decode(bytes.NewReader(assets.WhatsAppLogo))
		if banCheckLogoErr != nil {
			banCheckLogoErr = fmt.Errorf("decode WhatsApp card logo: %w", banCheckLogoErr)
		}
	})
	return banCheckLogo, banCheckLogoErr
}

func drawBanCheckText(dc *gg.Context, fonts *banCheckCardFonts, text string, x, baseline, size, weight int, fill color.Color, maxWidth, minSize int) {
	face := banCheckFontForWeight(fonts, weight)
	for current := size; current >= minSize; current-- {
		dc.SetFontFace(newFace(face, float64(current*banCheckCardScale)))
		width, _ := dc.MeasureString(text)
		if width <= float64(maxWidth) || current == minSize {
			break
		}
	}
	dc.SetColor(fill)
	dc.DrawString(text, float64(x), float64(baseline))
}

func banCheckFontForWeight(fonts *banCheckCardFonts, weight int) *truetype.Font {
	switch {
	case weight >= 800:
		return fonts.extra
	case weight >= 700:
		return fonts.bold
	case weight >= 600:
		return fonts.semiBold
	case weight >= 500:
		return fonts.medium
	default:
		return fonts.regular
	}
}

func drawBanCheckClock(dc *gg.Context, centerX, centerY, diameter int) {
	radius := float64(diameter) / 2
	stroke := math.Max(2, math.Round(float64(diameter)*0.062))
	dc.SetColor(color.NRGBA{R: 150, G: 151, B: 162, A: 255})
	dc.SetLineWidth(stroke)
	dc.DrawCircle(float64(centerX), float64(centerY), radius)
	dc.Stroke()
	dc.DrawLine(float64(centerX), float64(centerY), float64(centerX), float64(centerY)-radius*0.56)
	dc.DrawLine(float64(centerX), float64(centerY), float64(centerX)+radius*0.40, float64(centerY)+radius*0.30)
	dc.Stroke()
}

func formatBanCheckCardPhone(number string) string {
	var digits strings.Builder
	for _, r := range number {
		if r >= '0' && r <= '9' {
			digits.WriteRune(r)
		}
	}
	raw := digits.String()
	switch {
	case len(raw) == 0:
		return "+"
	case strings.HasPrefix(raw, "91") && len(raw) == 12:
		return "+91 " + raw[2:7] + " " + raw[7:]
	case strings.HasPrefix(raw, "1") && len(raw) == 11:
		return "+1 " + raw[1:4] + " " + raw[4:7] + " " + raw[7:]
	default:
		return "+" + raw
	}
}

func applyBanCheckCardMask(canvas, mask *image.RGBA) {
	for y := 0; y < canvas.Bounds().Dy(); y++ {
		for x := 0; x < canvas.Bounds().Dx(); x++ {
			offset := canvas.PixOffset(x, y)
			maskAlpha := uint16(mask.Pix[mask.PixOffset(x, y)+3])
			if maskAlpha == 255 {
				continue
			}
			for channel := 0; channel < 4; channel++ {
				canvas.Pix[offset+channel] = uint8(uint16(canvas.Pix[offset+channel]) * maskAlpha / 255)
			}
		}
	}
}
