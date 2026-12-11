package benchmark

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
)

// Fixtures are original generated geometric/textured patterns, never user files.
// Pixel generation is deterministic; encoded hashes are recorded, not assumed
// stable across Go encoder versions.
func GenerateFixtures(dir string, n int) ([]Fixture, error) {
	if n != 2 && n != 10 && n != 25 {
		return nil, errors.New("unsupported fixture count")
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return nil, err
	}
	var fixtures []Fixture
	for i := 0; i < n; i++ {
		w, h := 320+(i%3)*64, 240+(i%2)*48
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				a := uint8(255)
				if i%2 == 0 && x < w/4 {
					a = 160
				}
				img.SetNRGBA(x, y, color.NRGBA{uint8((x*3 + y + i*17) % 256), uint8((y*5 + x/8 + i*11) % 256), uint8((x ^ y) + i*7), a})
			}
		}
		ext, format := ".png", "png"
		if i%2 == 1 {
			ext, format = ".jpg", "jpeg"
		}
		name := fmt.Sprintf("fixture-%02d%s", i+1, ext)
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return nil, err
		}
		if format == "png" {
			err = png.Encode(f, img)
		} else {
			err = jpeg.Encode(f, img, &jpeg.Options{Quality: 82})
		}
		closeErr := f.Close()
		if err != nil {
			return nil, err
		}
		if closeErr != nil {
			return nil, closeErr
		}
		fixture, err := InspectFixture(dir, name)
		if err != nil {
			return nil, err
		}
		fixtures = append(fixtures, fixture)
	}
	return fixtures, nil
}

func InspectFixture(dir, name string) (Fixture, error) {
	if filepath.Base(name) != name || name == "." {
		return Fixture{}, errors.New("unsafe fixture name")
	}
	f, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		return Fixture{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > 256<<10 {
		return Fixture{}, errors.New("fixture must be a regular image no larger than 256 KiB")
	}
	cfg, format, err := image.DecodeConfig(f)
	if err != nil || (format != "png" && format != "jpeg") || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 512 || cfg.Height > 512 {
		return Fixture{}, errors.New("invalid or oversized benchmark fixture")
	}
	if _, err = f.Seek(0, 0); err != nil {
		return Fixture{}, err
	}
	img, fullFormat, err := image.Decode(f)
	if err != nil || fullFormat != format || img.Bounds().Dx() != cfg.Width || img.Bounds().Dy() != cfg.Height {
		return Fixture{}, errors.New("incomplete benchmark image")
	}
	if _, err = f.Seek(0, 0); err != nil {
		return Fixture{}, err
	}
	hash := sha256.New()
	if _, err = io.Copy(hash, f); err != nil {
		return Fixture{}, err
	}
	return Fixture{Name: name, Format: format, Width: cfg.Width, Height: cfg.Height, Bytes: st.Size(), SHA256: hex.EncodeToString(hash.Sum(nil))}, nil
}
