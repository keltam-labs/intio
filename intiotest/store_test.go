package intiotest_test

import (
	"testing"

	"github.com/keltam-labs/intio"
	"github.com/keltam-labs/intio/intiotest"
)

func TestMemoryStore(t *testing.T) {
	intiotest.TestStore(t, func(*testing.T) intio.Store { return intiotest.NewStore() })
}
