package docker

import (
	"errors"
	"strings"
	"testing"
)

func TestRemoteBinds(t *testing.T) {
	folder := func(source string) bind { return bind{folder: "/vagrant", source: source, target: "/vagrant"} }
	for _, tc := range []struct {
		name   string
		remote string
		binds  []bind
		refuse bool
	}{
		{name: "local engine", binds: []bind{folder(`C:\project`)}},
		{name: "drive path", remote: "build.example", binds: []bind{folder(`C:\project`)}, refuse: true},
		{name: "drive path with slashes", remote: "build.example", binds: []bind{folder("d:/project")}, refuse: true},
		{name: "UNC path", remote: "build.example", binds: []bind{folder(`\\server\share`)}, refuse: true},
		{name: "path of the engine", remote: "build.example", binds: []bind{folder("/srv/project")}},
		// A volume names a path of the engine's computer on purpose.
		{name: "volume", remote: "build.example", binds: []bind{{source: `C:\data`, target: "/data"}}},
		{name: "no drive letter", remote: "build.example", binds: []bind{folder("1:/x")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := remoteBinds(tc.remote, tc.binds)
			if !tc.refuse {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			if !errors.Is(err, ErrSyncedFolder) || !strings.Contains(err.Error(), "build.example") ||
				!strings.Contains(err.Error(), "disabled: true") {
				t.Fatalf("error = %v", err)
			}
		})
	}
}
