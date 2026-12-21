package config

import "testing"

// docker.ports, docker.expose and docker.volumes come from the project file.
func FuzzDockerSpecs(f *testing.F) {
	f.Add("8080:80")
	f.Add("127.0.0.1:53:53/udp")
	f.Add("[::1]:1000-1002:2000-2002/sctp")
	f.Add(`C:\data:/data:ro`)
	f.Add("1-65535")
	f.Fuzz(func(t *testing.T, spec string) {
		for _, parse := range []func(string) ([]DockerPort, error){ParseDockerPorts, ParseDockerExpose} {
			ports, err := parse(spec)
			if err != nil {
				continue
			}
			if len(ports) == 0 {
				t.Fatalf("%q gave no port and no error", spec)
			}
			for _, p := range ports {
				if p.Container < 1 || p.Container > 65535 || p.Host < 0 || p.Host > 65535 {
					t.Fatalf("%q gave the port %+v", spec, p)
				}
				switch p.Protocol {
				case "tcp", "udp", "sctp":
				default:
					t.Fatalf("%q gave the protocol %q", spec, p.Protocol)
				}
			}
		}
		if v, err := ParseDockerVolume(spec); err == nil && v.Target == "" {
			t.Fatalf("%q gave a volume without a target", spec)
		}
	})
}
