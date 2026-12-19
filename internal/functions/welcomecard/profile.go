package welcomecard

import (
	"fmt"
	"strings"

	"github.com/SafwanGanz/Sonicos/internal/functions/community"
	"github.com/fogleman/gg"
)

// GenerateProfileJPEG uses the group activity card's palette, folio and typefaces.
func GenerateProfileJPEG(p community.Player, themeMode string) ([]byte, []byte, int, int, error) {
	f, err := defaultFontSet()
	if err != nil {
		return nil, nil, 0, 0, err
	}
	const w, h = 1600, 900
	dc := gg.NewContext(w, h)
	bg, ink, accent, secondary, light := resolvePalette(themeMode, Theme{})
	drawEditorialBackdrop(dc, nil, w, 0, 0, 0, 1, bg, light)
	drawFolioBar(dc, f.monoBold, 80, w-80, 66, 110, "MEMBER PROFILE", accent, light, false, 1)

	name := strings.TrimSpace(cleanDisplayText(f.sansBlack, p.Name))
	if name == "" {
		name = "Group member"
	}
	dc.SetColor(ink)
	dc.SetFontFace(newFace(f.sansBlack, 90))
	dc.DrawString(ellipsizeSingle(dc, name, 1440), 76, 245)
	dc.SetColor(secondary)
	dc.SetFontFace(newFace(f.serifBoldItalic, 54))
	dc.DrawString(fmt.Sprintf("Level %d", p.Level()), 80, 341)
	rank := "UNRANKED"
	if p.Rank > 0 {
		rank = fmt.Sprintf("RANK #%d", p.Rank)
	}
	dc.SetFontFace(newFace(f.monoBold, 24))
	progress := fmt.Sprintf("%s   /   %d XP TO LEVEL %d", rank, 100-p.XP%100, p.Level()+1)
	drawTrackedAt(dc, progress, w-80-measureTracked(dc, progress, 3), 335, 3)
	rule := secondary
	rule.A = 55
	dc.SetColor(rule)
	dc.DrawRectangle(80, 386, 1440, 14)
	dc.Fill()
	dc.SetColor(accent)
	dc.DrawRectangle(80, 386, 1440*float64(p.XP%100)/100, 14)
	dc.Fill()
	for i, item := range []struct {
		title string
		n     int
	}{{"TOTAL XP", p.XP}, {"WEEKLY XP", p.Weekly}, {"GAME WINS", p.Wins}, {"DAY STREAK", p.Streak}} {
		x := 80 + float64(i)*369
		dc.SetFontFace(newFace(f.monoBold, 22))
		dc.SetColor(secondary)
		drawTrackedAt(dc, item.title, x, 492, 3)
		dc.SetColor(ink)
		lines, _ := fitLines(dc, f.sansBlack, fmt.Sprint(item.n), 324, 76, 32, 1)
		dc.DrawString(lines[0], x, 588)
	}
	dc.SetColor(rule)
	dc.DrawRectangle(80, 663, 1440, 2)
	dc.Fill()
	dc.SetColor(secondary)
	dc.SetFontFace(newFace(f.monoBold, 22))
	drawTrackedAt(dc, "BADGES", 80, 734, 3)
	badges := p.Badges()
	if len(badges) == 0 {
		dc.SetFontFace(newFace(f.serifBoldItalic, 36))
		dc.DrawString("Chat or win a challenge to earn your first badge.", 80, 814)
	} else {
		dc.SetFontFace(newFace(f.sansBold, 30))
		x := 80.0
		for _, badge := range badges {
			dc.SetColor(accent)
			dc.DrawRectangle(x, 792, 14, 14)
			dc.Fill()
			dc.SetColor(ink)
			dc.DrawString(badge, x+27, 810)
			width, _ := dc.MeasureString(badge)
			x += width + 67
		}
	}
	return encodeJPEGWithThumb(dc.Image())
}
