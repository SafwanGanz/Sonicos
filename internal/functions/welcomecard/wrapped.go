package welcomecard

import (
	"bytes"
	_ "embed"
	"fmt"
	"html/template"

	"github.com/SafwanGanz/Sonicos/internal/functions/community"
	"github.com/fogleman/gg"
)

//go:embed wrapped.html
var wrappedTemplate string
var wrappedHTML = template.Must(template.New("wrapped").Parse(wrappedTemplate))

func WrappedHTML(r community.Recap, mode string) ([]byte, error) {
	var out bytes.Buffer
	theme := DefaultTheme()
	if isLightMode(mode) {
		theme = LightTheme()
	}
	err := wrappedHTML.Execute(&out, struct {
		community.Recap
		Theme Theme
	}{r, theme})
	return out.Bytes(), err
}

func WrappedJPEG(r community.Recap, mode string) ([]byte, []byte, int, int, error) {
	f, err := defaultFontSet()
	if err != nil {
		return nil, nil, 0, 0, err
	}
	const w, h = 1440, 1000
	dc := gg.NewContext(w, h)
	bg, ink, accent, sec, light := resolvePalette(mode, Theme{})
	drawEditorialBackdrop(dc, nil, w, 0, 0, 0, 1, bg, light)
	drawFolioBar(dc, f.monoBold, 64, w-64, 60, 100, "GROUP WRAPPED", accent, light, false, 1)
	dc.SetColor(ink)
	dc.SetFontFace(newFace(f.sansBlack, 72))
	dc.DrawString(ellipsizeSingle(dc, cleanDisplayText(f.sansBlack, r.Group), w-128), 60, 203)
	dc.SetColor(sec)
	dc.SetFontFace(newFace(f.serifBoldItalic, 38))
	dc.DrawString(r.Period, 64, 268)
	for i, v := range []struct {
		label string
		value int
	}{{"GROUP XP", r.XP}, {"QUIZ WINS", r.Wins}, {"SCORING MEMBERS", r.Members}} {
		x := 64 + float64(i)*448
		dc.SetFontFace(newFace(f.monoBold, 23))
		dc.SetColor(sec)
		drawTrackedAt(dc, v.label, x, 353, 2)
		dc.SetFontFace(newFace(f.sansBlack, 70))
		dc.SetColor(ink)
		dc.DrawString(fmt.Sprint(v.value), x, 442)
	}
	dc.SetColor(accent)
	dc.DrawRectangle(64, 478, w-128, 4)
	dc.Fill()
	column := func(x float64, title string, leaders []community.Leader, unit string) {
		dc.SetColor(ink)
		dc.SetFontFace(newFace(f.sansBlack, 38))
		dc.DrawString(title, x, 558)
		if len(leaders) == 0 {
			dc.SetColor(sec)
			dc.SetFontFace(newFace(f.serifBoldItalic, 29))
			dc.DrawString("No wins recorded yet", x, 630)
			return
		}
		for i, l := range leaders {
			y := 627 + float64(i)*62
			dc.SetColor(accent)
			dc.SetFontFace(newFace(f.monoBold, 24))
			dc.DrawString(fmt.Sprintf("%02d", l.Rank), x, y)
			dc.SetColor(ink)
			dc.SetFontFace(newFace(f.sansBold, 32))
			dc.DrawString(ellipsizeSingle(dc, cleanDisplayText(f.sansBold, l.Name), 396), x+59, y)
			dc.SetColor(sec)
			dc.SetFontFace(newFace(f.monoBold, 25))
			dc.DrawStringAnchored(fmt.Sprintf("%d %s", l.Points, unit), x+625, y, 1, 0)
		}
	}
	column(64, "XP leaders", r.XPLeaders, "XP")
	column(752, "Quiz wins", r.WinLeaders, "")
	dc.SetColor(sec)
	dc.SetFontFace(newFace(f.monoBold, 22))
	dc.DrawString(r.Coverage, 64, 955)
	return encodeJPEGWithThumb(dc.Image())
}
