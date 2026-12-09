package images

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"github.com/6kCraze/cloudforge/internal/jobs"
	"github.com/google/uuid"
)

func operationJob(t *testing.T, s *Store, kind string, raw []byte, options string) jobs.Job {
	t.Helper()
	input, err := s.SaveStableInput(context.Background(), bytes.NewReader(raw), uuid.NewString(), "", jobs.ImageOutputLimit(kind))
	if err != nil {
		t.Fatal(err)
	}
	normalized, err := jobs.NormalizeImageOptions(kind, json.RawMessage(options))
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(jobs.ImagePayload{InputID: input.ID, InputWidth: input.Width, InputHeight: input.Height, Options: normalized})
	attempt := uuid.NewString()
	return jobs.Job{ID: uuid.NewString(), Type: kind, Payload: payload, AttemptID: &attempt}
}
func executeOperation(t *testing.T, s *Store, job jobs.Job) (jobs.ImageResult, image.Image) {
	t.Helper()
	raw, err := s.Execute(context.Background(), job)
	if err != nil {
		t.Fatal(err)
	}
	var result jobs.ImageResult
	if json.Unmarshal(raw, &result) != nil || jobs.ValidateImageResult(job, result) != nil {
		t.Fatal("metadata", string(raw))
	}
	file, err := s.OpenImageOutput(job.ID, result.AttemptID, result.OutputRef)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	stat, _ := file.Stat()
	decoded, format, err := image.Decode(file)
	if err != nil || format != result.Format || stat.Size() != result.Bytes || decoded.Bounds().Dx() != result.Width || decoded.Bounds().Dy() != result.Height {
		t.Fatal("decoded metadata", result, err)
	}
	return result, decoded
}
func TestResizeProcessorPixelsAndBounds(t *testing.T) {
	cases := []struct {
		name                 string
		inW, inH, outW, outH int
		options              string
	}{
		{"landscape", 16, 12, 8, 6, `{"width":8,"height":8,"output_format":"png"}`},
		{"portrait", 12, 16, 6, 8, `{"width":8,"height":8,"output_format":"png"}`},
		{"square", 16, 16, 8, 8, `{"width":8,"height":8,"output_format":"png"}`},
		{"small no upscale", 4, 2, 4, 2, `{"width":8,"height":8,"output_format":"png"}`},
		{"maximum bounded upscale", 1, 1, 1024, 1024, `{"width":1024,"height":1024,"allow_upscale":true,"output_format":"png"}`},
		{"JPEG output", 16, 12, 8, 6, `{"width":8,"height":8,"output_format":"jpeg","quality":100,"background":"#ffffff"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := openTestStorage(t)
			job := operationJob(t, s, jobs.TypeImageResize, encodedImage(t, tc.inW, tc.inH, "png", 255), tc.options)
			result, img := executeOperation(t, s, job)
			if result.Width != tc.outW || result.Height != tc.outH {
				t.Fatal("dimensions", result)
			}
			pixel := color.NRGBAModel.Convert(img.At(tc.outW/2, tc.outH/2)).(color.NRGBA)
			delta := func(a, b uint8) int {
				v := int(a) - int(b)
				if v < 0 {
					return -v
				}
				return v
			}
			if delta(pixel.R, 40) > 3 || delta(pixel.G, 80) > 3 || delta(pixel.B, 120) > 3 || pixel.A != 255 {
				t.Fatal("pixel content", pixel)
			}
			// A second execution with the same attempt cannot overwrite its result.
			if _, err := s.Execute(context.Background(), job); err == nil {
				t.Fatal("same attempt overwrote output")
			}
		})
	}
}
func TestBoundedImageEncoderRejectsOversize(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	for _, format := range []string{"png", "jpeg"} {
		var buffer bytes.Buffer
		if err := encodeImage(&buffer, img, format, 85, "#ffffff", 1); !errors.Is(err, ErrOutputTooLarge) {
			t.Fatal("output guard", format, err)
		}
		if buffer.Len() > 1 {
			t.Fatal("encoder wrote past budget")
		}
	}
}

func TestConvertProcessorFormatsAndAlpha(t *testing.T) {
	for _, tc := range []struct {
		name, input, output, background string
		alpha                           uint8
		want                            color.NRGBA
	}{
		{"JPEG to PNG", "jpeg", "png", "", 255, color.NRGBA{40, 80, 120, 255}},
		{"JPEG normalization", "jpeg", "jpeg", "#ffffff", 255, color.NRGBA{40, 80, 120, 255}},
		{"PNG alpha retained", "png", "png", "", 96, color.NRGBA{40, 80, 120, 96}},
		{"PNG to JPEG white default", "png", "jpeg", "", 0, color.NRGBA{255, 255, 255, 255}},
		{"PNG to JPEG explicit background", "png", "jpeg", "#112233", 0, color.NRGBA{17, 34, 51, 255}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := openTestStorage(t)
			o := map[string]any{"output_format": tc.output}
			if tc.output == "jpeg" {
				o["quality"] = 100
				if tc.background != "" {
					o["background"] = tc.background
				}
			}
			options, _ := json.Marshal(o)
			job := operationJob(t, s, jobs.TypeImageConvert, encodedImage(t, 8, 4, tc.input, tc.alpha), string(options))
			result, img := executeOperation(t, s, job)
			if result.Width != 8 || result.Height != 4 {
				t.Fatal("conversion resized input")
			}
			pixel := color.NRGBAModel.Convert(img.At(4, 2)).(color.NRGBA)
			if tc.input == "png" && tc.output == "png" && pixel != tc.want {
				t.Fatal("PNG pixels or alpha changed", pixel, tc.want)
			}
			for _, pair := range [][2]uint8{{pixel.R, tc.want.R}, {pixel.G, tc.want.G}, {pixel.B, tc.want.B}, {pixel.A, tc.want.A}} {
				d := int(pair[0]) - int(pair[1])
				if d < -3 || d > 3 {
					t.Fatalf("pixel %v != %v", pixel, tc.want)
				}
			}
		})
	}
}

func TestConversionRejectsDimensionsBeforeDecode(t *testing.T) {
	s, root := openTestStorage(t)
	raw := encodedImage(t, 2, 2, "png", 255)
	for _, dims := range [][2]uint32{{2049, 1}, {2048, 977}} {
		if _, err := s.SaveProcessingInput(context.Background(), bytes.NewReader(pngHeaderDimensions(raw, dims[0], dims[1])), uuid.NewString(), "", jobs.TypeImageConvert); !errors.Is(err, ErrDimensions) {
			t.Fatal("conversion dimensions", err)
		}
	}
	entries, _ := os.ReadDir(filepath.Join(root, "staging"))
	if len(entries) != 0 {
		t.Fatal("rejected source leaked staging")
	}
}

func TestConversionRealOutputCapIsPermanentAndLeavesNoCandidate(t *testing.T) {
	// One bounded 1 MP correctness fixture, not a throughput or stress run.
	img := image.NewNRGBA(image.Rect(0, 0, 1024, 1024))
	state := uint32(1234567)
	for i := 0; i < len(img.Pix); i += 4 {
		state ^= state << 13
		state ^= state >> 17
		state ^= state << 5
		img.Pix[i] = uint8(state)
		img.Pix[i+1] = uint8(state >> 8)
		img.Pix[i+2] = uint8(state >> 16)
		img.Pix[i+3] = 255
	}
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, img, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	s, root := openTestStorage(t)
	job := operationJob(t, s, jobs.TypeImageConvert, encoded.Bytes(), `{"output_format":"png"}`)
	if _, err := s.Execute(context.Background(), job); !errors.Is(err, ErrOutputTooLarge) || !errors.Is(err, jobs.ErrPermanentJob) {
		t.Fatal("oversized output was not permanently rejected", err)
	}
	for _, dir := range []string{"staging", "outputs"} {
		entries, _ := os.ReadDir(filepath.Join(root, dir))
		if len(entries) != 0 {
			t.Fatal("oversize retained candidate", dir)
		}
	}
}
