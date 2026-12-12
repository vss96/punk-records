package memory

import (
	"testing"

	"github.com/vss96/punk-records/internal/store/storetest"
)

func TestStoreContract(t *testing.T) {
	storetest.Run(t, New())
}
