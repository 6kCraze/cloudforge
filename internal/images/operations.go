package images

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	stddraw "image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"os"

	"github.com/6kCraze/cloudforge/internal/jobs"
	"golang.org/x/image/draw"
)

var ErrOutputTooLarge = errors.New("encoded output exceeds operation byte limit")

func (s *Store) executeImageOperation(ctx context.Context, job jobs.Job) (json.RawMessage, error) {
	payload, options, err := jobs.ParseImagePayload(job.Type, job.Payload)
	if err != nil {
		return nil, err
	}
	if job.AttemptID == nil || !validID(*job.AttemptID) || !validID(job.ID) {
		return nil, fmt.Errorf("%w: invalid output ownership", jobs.ErrPermanentJob)
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	input, err := s.root.Open("inputs/" + payload.InputID + "/image")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: missing input", jobs.ErrPermanentJob)
		}
		return nil, err
	}
	decoded, _, err := decodeOperationInput(input, job.Type)
	_ = input.Close()
	if err != nil {
		return nil, err
	}
	if decoded.Bounds().Dx() != payload.InputWidth || decoded.Bounds().Dy() != payload.InputHeight {
		return nil, fmt.Errorf("%w: input dimensions changed", jobs.ErrPermanentJob)
	}
	var outputImage image.Image = decoded
	if job.Type == jobs.TypeImageResize {
		width, height := jobs.FitImage(payload.InputWidth, payload.InputHeight, options.Width, options.Height, options.AllowUpscale)
		resized := image.NewNRGBA(image.Rect(0, 0, width, height))
		draw.ApproxBiLinear.Scale(resized, resized.Bounds(), decoded, decoded.Bounds(), draw.Src, nil)
		outputImage = resized
	}
	return s.publishImage(ctx, job, payload.InputID, outputImage, options.OutputFormat, options.Quality, options.Background)
}

func (s *Store) publishImage(ctx context.Context, job jobs.Job, inputID string, img image.Image, format string, quality int, background string) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	file, stage, err := s.stageOutput(inputID, *job.AttemptID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close(); _ = s.root.Remove(stage) }()
	if err = encodeImage(file, img, format, quality, background, jobs.ImageOutputLimit(job.Type)); err != nil {
		if errors.Is(err, ErrOutputTooLarge) {
			return nil, fmt.Errorf("%w: %w", jobs.ErrPermanentJob, err)
		}
		return nil, err
	}
	if err = file.Sync(); err != nil {
		return nil, err
	}
	stat, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if err = file.Close(); err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	mime, ref := jobs.ImageFormatContract(format)
	result := jobs.ImageResult{OutputID: job.ID, AttemptID: *job.AttemptID, Operation: job.Type, OutputRef: ref, MIMEType: mime, Format: format, Width: img.Bounds().Dx(), Height: img.Bounds().Dy(), Bytes: stat.Size()}
	if err = jobs.ValidateImageResult(job, result); err != nil {
		return nil, fmt.Errorf("%w: %w", jobs.ErrPermanentJob, err)
	}
	if err = s.finalizeNamedAttempt(stage, job.ID, *job.AttemptID, ref); err != nil {
		return nil, err
	}
	return json.Marshal(result)
}

func encodeImage(writer io.Writer, img image.Image, format string, quality int, background string, limit int64) error {
	bounded := &limitedWriter{writer: writer, remaining: limit}
	switch format {
	case "png":
		return png.Encode(bounded, img)
	case "jpeg":
		if quality < 1 || quality > 100 || len(background) != 7 || background[0] != '#' {
			return fmt.Errorf("%w: invalid JPEG encoding options", jobs.ErrPermanentJob)
		}
		rgb, err := hex.DecodeString(background[1:])
		if err != nil || len(rgb) != 3 {
			return fmt.Errorf("%w: invalid JPEG background", jobs.ErrPermanentJob)
		}
		opaque := image.NewRGBA(img.Bounds())
		stddraw.Draw(opaque, opaque.Bounds(), &image.Uniform{C: color.RGBA{R: rgb[0], G: rgb[1], B: rgb[2], A: 255}}, image.Point{}, stddraw.Src)
		stddraw.Draw(opaque, opaque.Bounds(), img, img.Bounds().Min, stddraw.Over)
		return jpeg.Encode(bounded, opaque, &jpeg.Options{Quality: quality})
	default:
		return fmt.Errorf("%w: unsupported output format", jobs.ErrPermanentJob)
	}
}
