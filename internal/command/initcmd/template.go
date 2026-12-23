// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package initcmd

import (
	"fmt"
	"strings"
	"text/template"
	"unicode"
)

// values is what a template is filled with.
type values struct {
	BoxName, BoxURL, BoxVersion string
	CPUs, Memory                int // Memory is in MB
}

// minimalTemplate is Vagrant's "Vagrantfile.min" in HCL.
const minimalTemplate = `vm {
  box = {{quote .BoxName}}
{{- if .BoxVersion}}
  box_version = {{quote .BoxVersion}}
{{- end}}
{{- if .BoxURL}}
  box_url = {{quote .BoxURL}}
{{- end}}

  # The size of the machine. Memory is in megabytes. Before a machine starts,
  # vgo checks that this computer has room for it.
  provider "virtualbox" {
    memory = {{.Memory}}
    cpus   = {{.CPUs}}
  }
  provider "hyperv" {
    memory = {{.Memory}}
    cpus   = {{.CPUs}}
  }
  provider "libvirt" {
    memory = {{.Memory}}
    cpus   = {{.CPUs}}
  }
}
`

// fullTemplate is the minimal one with examples. Every example is valid when its
// comment marks are removed, which a test checks.
const fullTemplate = `# The configuration of a vgo environment. Every setting is optional except
# vm.box. Run "vgo validate" after a change.

vm {
  # The box every machine is built from. You can search for boxes at
  # https://portal.cloud.hashicorp.com/vagrant/discover
  box = {{quote .BoxName}}
{{- if .BoxVersion}}
  box_version = {{quote .BoxVersion}}
{{- end}}
{{- if .BoxURL}}
  box_url = {{quote .BoxURL}}
{{- end}}

  # The host name of the machine.
  #~ hostname = "web"

  # Forward a port of the host to the machine: here "localhost:8080" reaches
  # port 80 in the machine. Set host_ip to keep it off the network.
  #~ network "forwarded_port" {
  #~   guest   = 80
  #~   host    = 8080
  #~   host_ip = "127.0.0.1"
  #~ }

  # The project folder is shared with the machine at /vagrant. This turns it
  # off.
  #~ synced_folder "." {
  #~   target   = "/vagrant"
  #~   disabled = true
  #~ }

  # The size of the machine. Memory is in megabytes. Before a machine starts,
  # vgo checks that this computer has room for it.
  provider "virtualbox" {
    memory = {{.Memory}}
    cpus   = {{.CPUs}}
  }
  provider "hyperv" {
    memory = {{.Memory}}
    cpus   = {{.CPUs}}
  }
  provider "libvirt" {
    memory = {{.Memory}}
    cpus   = {{.CPUs}}
  }
}
`

// exampleMark starts a commented example in fullTemplate. It is written out as a
// plain "#".
const exampleMark = "#~"

var functions = template.FuncMap{"quote": quote}

// render fills the template in text.
func render(name, text string, v values) (string, error) {
	t, err := template.New(name).Funcs(functions).Option("missingkey=error").Parse(text)
	if err != nil {
		return "", fmt.Errorf("read the template: %w", err)
	}
	var b strings.Builder
	if err := t.Execute(&b, v); err != nil {
		return "", fmt.Errorf("fill in the template: %w", err)
	}
	return b.String(), nil
}

// quote writes s as an HCL string that stands for exactly s.
func quote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i, r := range s {
		switch {
		case r == '\\' || r == '"':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case unicode.IsControl(r):
			fmt.Fprintf(&b, `\u%04x`, r)
		// "${" and "%{" would start a template in HCL.
		case (r == '$' || r == '%') && strings.HasPrefix(s[i+1:], "{"):
			b.WriteRune(r)
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
