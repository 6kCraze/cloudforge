package jobs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

const (
	MaxResizeDimension            = 1024
	MaxProcessedOutputBytes int64 = 2 << 20
	DefaultJPEGQuality            = 85
	MaxConvertDimension           = 2048
	MaxConvertPixels        int64 = 2_000_000
)

type ResizeOptions struct {
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	OutputFormat string `json:"output_format"`
	AllowUpscale bool   `json:"allow_upscale"`
	Quality      int    `json:"quality,omitempty"`
	Background   string `json:"background,omitempty"`
}
type ImagePayload struct {
	InputID     string          `json:"input_id"`
	InputWidth  int             `json:"input_width"`
	InputHeight int             `json:"input_height"`
	Options     json.RawMessage `json:"options"`
}
type ConvertOptions struct {
	OutputFormat string `json:"output_format"`
	Quality      int    `json:"quality,omitempty"`
	Background   string `json:"background,omitempty"`
}
type ImageResult struct {
	OutputID  string `json:"output_id"`
	AttemptID string `json:"attempt_id"`
	Operation string `json:"operation"`
	OutputRef string `json:"output_ref"`
	MIMEType  string `json:"mime_type"`
	Format    string `json:"format"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Bytes     int64  `json:"bytes"`
}

func IsImageOperation(kind string) bool {
	return kind == TypeImageThumbnail || kind == TypeImageResize || kind == TypeImageConvert
}
func ImageOutputLimit(kind string) int64 {
	if kind == TypeImageThumbnail {
		return 512 << 10
	}
	return MaxProcessedOutputBytes
}
func ImageFormatContract(format string) (mime, ref string) {
	switch format {
	case "png":
		return "image/png", "result.png"
	case "jpeg":
		return "image/jpeg", "result.jpg"
	}
	return "", ""
}
func strictImageJSON(raw []byte, value any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(value); err != nil {
		return err
	}
	if err := d.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("expected one JSON object")
	}
	return nil
}

var backgroundPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func NormalizeImageOptions(kind string, raw json.RawMessage) (json.RawMessage, error) {
	invalid := func(message string) (json.RawMessage, error) {
		return nil, &ValidationError{Field: "options", Message: message}
	}
	if kind == TypeImageThumbnail {
		if len(raw) > 0 {
			var value map[string]json.RawMessage
			if json.Unmarshal(raw, &value) != nil || value == nil || len(value) != 0 {
				return invalid("thumbnail accepts only an empty options object")
			}
		}
		return json.RawMessage(`{}`), nil
	}
	if kind != TypeImageResize && kind != TypeImageConvert {
		return nil, &ValidationError{Field: "operation", Message: "unsupported image operation"}
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return invalid("options must be an object")
	}
	for _, v := range fields {
		if string(bytes.TrimSpace(v)) == "null" {
			return invalid("null option values are not supported")
		}
	}
	var o ResizeOptions
	if kind == TypeImageResize {
		if strictImageJSON(raw, &o) != nil {
			return invalid("unknown or incorrectly typed resize options")
		}
		if o.Width < 1 || o.Height < 1 || o.Width > MaxResizeDimension || o.Height > MaxResizeDimension {
			return invalid("resize width and height must be between 1 and 1024")
		}
	} else {
		var c ConvertOptions
		if strictImageJSON(raw, &c) != nil {
			return invalid("unknown or incorrectly typed conversion options")
		}
		o.OutputFormat = c.OutputFormat
		o.Quality = c.Quality
		o.Background = c.Background
	}
	if o.OutputFormat != "png" && o.OutputFormat != "jpeg" {
		return invalid("output_format must be png or jpeg")
	}
	if o.OutputFormat == "png" {
		if _, ok := fields["quality"]; ok {
			return invalid("quality applies only to JPEG")
		}
		if _, ok := fields["background"]; ok {
			return invalid("background applies only to JPEG")
		}
	} else {
		if _, ok := fields["quality"]; !ok {
			o.Quality = DefaultJPEGQuality
		}
		if o.Quality < 1 || o.Quality > 100 {
			return invalid("JPEG quality must be between 1 and 100")
		}
		if _, ok := fields["background"]; !ok {
			o.Background = "#ffffff"
		}
		if !backgroundPattern.MatchString(o.Background) {
			return invalid("JPEG background must be #RRGGBB")
		}
		o.Background = strings.ToLower(o.Background)
	}
	var value any = o
	if kind == TypeImageConvert {
		value = ConvertOptions{OutputFormat: o.OutputFormat, Quality: o.Quality, Background: o.Background}
	}
	result, _ := json.Marshal(value)
	return result, nil
}

// Integer fit avoids floating point drift and never distorts to fill bounds.
func FitImage(width, height, boundWidth, boundHeight int, upscale bool) (int, int) {
	if !upscale && width <= boundWidth && height <= boundHeight {
		return width, height
	}
	if int64(boundWidth)*int64(height) <= int64(boundHeight)*int64(width) {
		return boundWidth, max(1, height*boundWidth/width)
	}
	return max(1, width*boundHeight/height), boundHeight
}
func ParseImagePayload(kind string, raw json.RawMessage) (ImagePayload, ResizeOptions, error) {
	var p ImagePayload
	var o ResizeOptions
	if strictImageJSON(raw, &p) != nil || !canonicalUUID(p.InputID) || p.InputWidth < 1 || p.InputHeight < 1 || p.InputWidth > 8192 || p.InputHeight > 8192 || int64(p.InputWidth)*int64(p.InputHeight) > 8_000_000 {
		return p, o, fmt.Errorf("%w: invalid image payload", ErrPermanentJob)
	}
	if kind == TypeImageConvert && (p.InputWidth > MaxConvertDimension || p.InputHeight > MaxConvertDimension || int64(p.InputWidth)*int64(p.InputHeight) > MaxConvertPixels) {
		return p, o, fmt.Errorf("%w: conversion input exceeds bounded dimensions", ErrPermanentJob)
	}
	normalized, err := NormalizeImageOptions(kind, p.Options)
	if err != nil {
		return p, o, err
	}
	p.Options = normalized
	if err = json.Unmarshal(normalized, &o); err != nil {
		return p, o, err
	}
	return p, o, nil
}
func ValidateImageResult(job Job, result ImageResult) error {
	p, o, err := ParseImagePayload(job.Type, job.Payload)
	if err != nil {
		return err
	}
	width, height := p.InputWidth, p.InputHeight
	if job.Type == TypeImageResize {
		width, height = FitImage(p.InputWidth, p.InputHeight, o.Width, o.Height, o.AllowUpscale)
	}
	mime, ref := ImageFormatContract(o.OutputFormat)
	if job.AttemptID == nil || !canonicalUUID(*job.AttemptID) || result.OutputID != job.ID || result.AttemptID != *job.AttemptID || result.Operation != job.Type || result.Format != o.OutputFormat || result.MIMEType != mime || result.OutputRef != ref || result.Width != width || result.Height != height || result.Bytes < 1 || result.Bytes > ImageOutputLimit(job.Type) {
		return errors.New("invalid or non-winning image output metadata")
	}
	return nil
}
