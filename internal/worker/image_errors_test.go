package worker

import (
	"fmt"
	"github.com/6kCraze/cloudforge/internal/images"
	"github.com/6kCraze/cloudforge/internal/jobs"
	"testing"
)

func TestOversizedImageOutputFailsPermanently(t *testing.T) {
	err := fmt.Errorf("%w: %w", jobs.ErrPermanentJob, images.ErrOutputTooLarge)
	if !permanentFailure(err) || permanentCode(err) != "output_too_large" {
		t.Fatal("oversize output was classified as retryable")
	}
}
