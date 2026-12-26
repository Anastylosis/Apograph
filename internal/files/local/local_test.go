package local

import (
	"testing"

	"github.com/Anastylosis/Apograph/internal/files/fstest"
)

func TestConformance(t *testing.T) {
	fstest.Run(t, FS{}, fstest.TempDir(t))
}
