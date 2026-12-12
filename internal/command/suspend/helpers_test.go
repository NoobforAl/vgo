package suspend

import (
	"testing"

	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/plugin"
)

func registryOf(t *testing.T, d core.ProviderDescriptor) core.Registry {
	t.Helper()
	r := &plugin.Registry{}
	if err := r.RegisterProvider(d); err != nil {
		t.Fatal(err)
	}
	return r
}
