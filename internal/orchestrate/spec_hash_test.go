package orchestrate

import (
	"testing"

	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

func TestSpecHashChangesOnResourceLimits(t *testing.T) {
	base := &reconcile.DesiredContainer{
		Name:  "sld-app-web",
		Image: "php:8.3",
	}
	h0 := specHash(base)

	withMem := *base
	withMem.MemoryBytes = 512 << 20
	hMem := specHash(&withMem)
	if hMem == h0 {
		t.Fatal("specHash did not change when MemoryBytes was set")
	}

	withCPU := *base
	withCPU.NanoCPUs = 1_500_000_000
	hCPU := specHash(&withCPU)
	if hCPU == h0 || hCPU == hMem {
		t.Fatal("specHash did not change when NanoCPUs was set")
	}

	// Clearing limits returns the original hash so containers without limits stay unchanged.
	cleared := withMem
	cleared.MemoryBytes = 0
	if specHash(&cleared) != h0 {
		t.Fatal("specHash for zero limits must match base hash")
	}
}

