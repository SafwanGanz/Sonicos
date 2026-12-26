package welcomecard

import (
	"bytes"
	"image"
	_ "image/jpeg"
	"testing"
	"time"
)

func TestGenerateBanCheckCardJPEG(t *testing.T) {
	checkedAt := time.Date(2026, time.December, 27, 2, 30, 0, 0, time.Local)
	active, thumb, width, height, err := GenerateBanCheckCardJPEG("+919562123456", "ACTIVE", checkedAt)
	if err != nil {
		t.Fatal(err)
	}
	if width != banCheckCardWidth || height != banCheckCardHeight {
		t.Fatalf("card dimensions = %dx%d, want %dx%d", width, height, banCheckCardWidth, banCheckCardHeight)
	}
	img, format, err := image.Decode(bytes.NewReader(active))
	if err != nil {
		t.Fatal(err)
	}
	if format != "jpeg" || img.Bounds().Dx() != banCheckCardWidth || img.Bounds().Dy() != banCheckCardHeight {
		t.Fatalf("encoded image = %s %v", format, img.Bounds())
	}
	thumbImage, _, err := image.Decode(bytes.NewReader(thumb))
	if err != nil {
		t.Fatal(err)
	}
	if thumbImage.Bounds().Dx() != thumbMaxW {
		t.Fatalf("thumbnail width = %d, want %d", thumbImage.Bounds().Dx(), thumbMaxW)
	}

	banned, _, _, _, err := GenerateBanCheckCardJPEG("+919562123456", "BANNED", checkedAt)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(active, banned) {
		t.Fatal("active and banned cards should differ")
	}
}

func TestFormatBanCheckCardTimeUsesKolkata24HourClock(t *testing.T) {
	location, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		t.Fatal(err)
	}
	checkedAt := time.Date(2026, time.December, 27, 1, 15, 0, 0, time.UTC)
	if got, want := formatBanCheckCardTime(checkedAt, location), "Dec 27, 2026 • 06:45 IST"; got != want {
		t.Fatalf("formatted time = %q, want %q", got, want)
	}
}
