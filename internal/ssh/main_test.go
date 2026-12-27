package ssh

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	progressEvery = 0 // copies here are over in a moment, and tests act in the middle
	os.Exit(m.Run())
}
