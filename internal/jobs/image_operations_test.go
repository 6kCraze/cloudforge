package jobs

import (
	"encoding/json"
	"testing"
)

func TestResizeOptionsAndFit(t *testing.T) {
	raw, err := NormalizeImageOptions(TypeImageResize, json.RawMessage(`{"width":800,"height":800,"output_format":"jpeg"}`))
	if err != nil {
		t.Fatal(err)
	}
	var o ResizeOptions
	_ = json.Unmarshal(raw, &o)
	if o.Quality != 85 || o.Background != "#ffffff" || o.AllowUpscale {
		t.Fatal("defaults", string(raw))
	}
	w, h := FitImage(1600, 1200, o.Width, o.Height, o.AllowUpscale)
	if w != 800 || h != 600 {
		t.Fatal("aspect ratio", w, h)
	}
	for _, r := range []string{
		`{"width":0,"height":1,"output_format":"png"}`, `{"width":1,"height":-1,"output_format":"png"}`,
		`{"width":1025,"height":1,"output_format":"png"}`, `{"width":1,"height":1,"output_format":"webp"}`,
		`{"width":1,"height":1,"output_format":"jpeg","quality":0}`, `{"width":1,"height":1,"output_format":"jpeg","quality":101}`,
		`{"width":1,"height":1,"output_format":"png","quality":85}`, `{"width":1,"height":1,"output_format":"png","extra":1}`,
		`{"width":1,"height":1,"output_format":"jpeg","background":"black"}`, `{"width":1,"height":1,"output_format":"png","allow_upscale":null}`,
	} {
		if _, err := NormalizeImageOptions(TypeImageResize, json.RawMessage(r)); err == nil {
			t.Fatal("invalid resize accepted", r)
		}
	}
	if _, err := NormalizeImageOptions(TypeImageResize, json.RawMessage(`{"width":1024,"height":1024,"output_format":"png","allow_upscale":true}`)); err != nil {
		t.Fatal("maximum bounds", err)
	}
	if w, h = FitImage(8, 4, 100, 100, false); w != 8 || h != 4 {
		t.Fatal("upscaled without permission")
	}
	if w, h = FitImage(8, 4, 100, 100, true); w != 100 || h != 50 {
		t.Fatal("bounded upscale")
	}
}

func TestConvertOptionsAndSourceBounds(t *testing.T) {
	raw, err := NormalizeImageOptions(TypeImageConvert, json.RawMessage(`{"output_format":"jpeg"}`))
	if err != nil {
		t.Fatal(err)
	}
	var o ConvertOptions
	_ = json.Unmarshal(raw, &o)
	if o.Quality != 85 || o.Background != "#ffffff" {
		t.Fatal("JPEG defaults", string(raw))
	}
	for _, bad := range []string{`{}`, `{"output_format":"webp"}`, `{"output_format":"jpeg","quality":-1}`, `{"output_format":"jpeg","quality":101}`, `{"output_format":"jpeg","quality":null}`, `{"output_format":"jpeg","background":"../black"}`, `{"output_format":"png","quality":85}`, `{"output_format":"png","width":100}`} {
		if _, err := NormalizeImageOptions(TypeImageConvert, json.RawMessage(bad)); err == nil {
			t.Fatal("invalid conversion accepted", bad)
		}
	}
	for _, dims := range [][2]int{{2049, 1}, {2048, 977}} {
		p, _ := json.Marshal(ImagePayload{InputID: "11111111-1111-4111-8111-111111111111", InputWidth: dims[0], InputHeight: dims[1], Options: raw})
		if _, _, err := ParseImagePayload(TypeImageConvert, p); err == nil {
			t.Fatal("excessive conversion input", dims)
		}
	}
}
