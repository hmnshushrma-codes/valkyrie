package meta

import (
	"bytes"
	"errors"
	"math/rand"
	"testing"
	"time"

	"github.com/valkyrie-sorter/valkyrie/internal/fixture"
)

func run(t *testing.T, data []byte, f func(*bytes.Reader, int64) (time.Time, error)) (time.Time, error) {
	t.Helper()
	return f(bytes.NewReader(data), int64(len(data)))
}

var shot = time.Date(2023, 7, 14, 18, 5, 9, 0, time.Local)

func TestExifJPEG(t *testing.T) {
	got, err := run(t, fixture.JPEG(shot, "pixels"), func(r *bytes.Reader, n int64) (time.Time, error) { return ExifJPEG(r, n) })
	if err != nil || !got.Equal(shot) {
		t.Fatalf("got %v %v want %v", got, err, shot)
	}
	if _, err := run(t, fixture.PlainJPEG("x"), func(r *bytes.Reader, n int64) (time.Time, error) { return ExifJPEG(r, n) }); !errors.Is(err, ErrNoDate) {
		t.Fatalf("plain JPEG: %v", err)
	}
}

func TestExifTIFF(t *testing.T) {
	got, err := run(t, fixture.TIFF(shot), func(r *bytes.Reader, n int64) (time.Time, error) { return ExifTIFF(r, n) })
	if err != nil || !got.Equal(shot) {
		t.Fatalf("got %v %v", got, err)
	}
}

func TestExifPNG(t *testing.T) {
	got, err := run(t, fixture.PNG(shot), func(r *bytes.Reader, n int64) (time.Time, error) { return ExifPNG(r, n) })
	if err != nil || !got.Equal(shot) {
		t.Fatalf("got %v %v", got, err)
	}
}

func TestExifHEIC(t *testing.T) {
	got, err := run(t, fixture.HEIC(shot), func(r *bytes.Reader, n int64) (time.Time, error) { return ExifHEIC(r, n) })
	if err != nil || !got.Equal(shot) {
		t.Fatalf("got %v %v", got, err)
	}
}

func TestVideoCreationTime(t *testing.T) {
	want := time.Date(2024, 3, 2, 10, 30, 0, 0, time.UTC)
	for _, v := range []byte{0, 1} {
		got, err := run(t, fixture.MP4(want, v, "frames"), func(r *bytes.Reader, n int64) (time.Time, error) { return VideoCreationTime(r, n) })
		if err != nil || !got.Equal(want) {
			t.Fatalf("version %d: got %v %v", v, got, err)
		}
	}
	if _, err := run(t, fixture.MP4(time.Time{}, 0, "x"), func(r *bytes.Reader, n int64) (time.Time, error) { return VideoCreationTime(r, n) }); !errors.Is(err, ErrNoDate) {
		t.Fatalf("zero time should be missing, got %v", err)
	}
}

// Truncated or random input must fail cleanly, never panic or hang.
func TestReadersSurviveGarbage(t *testing.T) {
	readers := map[string]func(*bytes.Reader, int64) (time.Time, error){
		"jpeg": func(r *bytes.Reader, n int64) (time.Time, error) { return ExifJPEG(r, n) },
		"tiff": func(r *bytes.Reader, n int64) (time.Time, error) { return ExifTIFF(r, n) },
		"png":  func(r *bytes.Reader, n int64) (time.Time, error) { return ExifPNG(r, n) },
		"heic": func(r *bytes.Reader, n int64) (time.Time, error) { return ExifHEIC(r, n) },
		"mp4":  func(r *bytes.Reader, n int64) (time.Time, error) { return VideoCreationTime(r, n) },
	}
	samples := [][]byte{
		fixture.JPEG(shot, "x"), fixture.TIFF(shot), fixture.PNG(shot),
		fixture.HEIC(shot), fixture.MP4(shot.UTC(), 0, "x"), fixture.MP4(shot.UTC(), 1, "x"),
	}
	rng := rand.New(rand.NewSource(1))
	for name, f := range readers {
		for _, s := range samples {
			for cut := 0; cut < len(s); cut++ {
				_, _ = run(t, s[:cut], f)
			}
			for i := 0; i < 300; i++ {
				m := append([]byte(nil), s...)
				for j := 0; j < 1+rng.Intn(4); j++ {
					m[rng.Intn(len(m))] = byte(rng.Intn(256))
				}
				_, _ = run(t, m, f)
			}
		}
		_ = name
	}
}

func FuzzReaders(f *testing.F) {
	f.Add(fixture.JPEG(shot, "x"))
	f.Add(fixture.HEIC(shot))
	f.Add(fixture.MP4(shot.UTC(), 1, "x"))
	f.Add(fixture.PNG(shot))
	f.Fuzz(func(t *testing.T, data []byte) {
		r := bytes.NewReader(data)
		n := int64(len(data))
		_, _ = ExifJPEG(r, n)
		_, _ = ExifTIFF(r, n)
		_, _ = ExifPNG(r, n)
		_, _ = ExifHEIC(r, n)
		_, _ = VideoCreationTime(r, n)
	})
}
