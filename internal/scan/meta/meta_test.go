package meta

import (
	"bytes"
	"errors"
	"io"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/hmnshushrma-codes/valkyrie/internal/fixture"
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

func TestDocumentDates(t *testing.T) {
	ist := time.FixedZone("", 5*3600+30*60)
	created := time.Date(2019, 11, 3, 14, 5, 6, 0, ist)
	if got, err := runAt(t, fixture.PDF(created), PDFCreated); err != nil || !got.Equal(created) {
		t.Errorf("pdf: %v %v", got, err)
	}
	utc := time.Date(2018, 2, 1, 9, 0, 0, 0, time.UTC)
	if got, err := runAt(t, fixture.PDF(utc), PDFCreated); err != nil || !got.Equal(utc) {
		t.Errorf("pdf utc: %v %v", got, err)
	}
	if got, err := runAt(t, fixture.DOCX(created), OfficeCreated); err != nil || !got.Equal(created) {
		t.Errorf("docx: %v %v", got, err)
	}
	local := time.Date(2017, 6, 7, 8, 9, 10, 0, time.Local)
	if got, err := runAt(t, fixture.ODT(local), OfficeCreated); err != nil || !got.Equal(local) {
		t.Errorf("odt: %v %v", got, err)
	}
	// Dates that are really "unknown", or unreadable metadata.
	for name, data := range map[string][]byte{
		"compressed pdf":   fixture.PDFNoDate(),
		"1601 placeholder": fixture.DOCX(time.Date(1601, 1, 1, 0, 0, 0, 0, time.UTC)),
		"future":           fixture.PDF(time.Now().AddDate(2, 0, 0)),
		"not a pdf":        []byte("hello"),
	} {
		f := PDFCreated
		if strings.Contains(name, "1601") {
			f = OfficeCreated
		}
		if got, err := runAt(t, data, f); !errors.Is(err, ErrNoDate) {
			t.Errorf("%s: %v %v", name, got, err)
		}
	}
	if _, err := runAt(t, fixture.Zip(), OfficeCreated); !errors.Is(err, ErrNoDate) {
		t.Errorf("plain zip: %v", err)
	}
}

func TestPDFLaterUpdateWins(t *testing.T) {
	first := time.Date(2015, 1, 1, 0, 0, 0, 0, time.UTC)
	second := time.Date(2016, 1, 1, 0, 0, 0, 0, time.UTC)
	data := append(fixture.PDF(first), fixture.PDF(second)[len("%PDF-1.4\n"):]...)
	if got, err := runAt(t, data, PDFCreated); err != nil || !got.Equal(second) {
		t.Errorf("%v %v", got, err)
	}
}

func TestRawPhotoMagics(t *testing.T) {
	shot := time.Date(2022, 3, 4, 5, 6, 7, 0, time.Local)
	tiff := fixture.TIFF(shot)
	for name, magic := range map[string]string{"orf": "RO", "rw2": "U\x00"} {
		data := append([]byte(nil), tiff...)
		if string(data[:2]) != "II" {
			t.Skip("fixture is big-endian")
		}
		copy(data[2:4], magic)
		if got, err := runAt(t, data, ExifTIFF); err != nil || !got.Equal(shot) {
			t.Errorf("%s: %v %v", name, got, err)
		}
	}
}

func runAt(t *testing.T, data []byte, f func(io.ReaderAt, int64) (time.Time, error)) (time.Time, error) {
	t.Helper()
	return f(bytes.NewReader(data), int64(len(data)))
}
