// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package provision

import (
	"context"
	"regexp"
	"strings"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/guest"
)

const (
	getPip     = "curl https://bootstrap.pypa.io/get-pip.py | sudo python"
	ansibleApt = apt + `install -y -qq --option "Dpkg::Options::=--force-confold" `
	// linkPython gives Alpine the names that pip and Ansible may look for.
	linkPython = "if [ ! -e /usr/bin/python ]; then ln -sf python3 /usr/bin/python ; fi"
)

var elRelease = regexp.MustCompile(`el(\d+)`)

// checkAndInstallAnsible installs Ansible when install says so and it is
// missing or of another version, then checks that it is there.
func checkAndInstallAnsible(ctx context.Context, in inside, a *config.Ansible) error {
	version := a.Version.V
	wanted := version != "" && version != "latest"
	installedVersion := func() (string, error) {
		return in.output(ctx, "read the version of Ansible", "python3 -c \""+ansibleVersion+"\"", false)
	}
	if a.Install.V {
		present := false
		if version != "latest" {
			var err error
			if present, err = in.test(ctx, `test -x "$(command -v ansible)"`, false); err != nil {
				return err
			}
			if present && wanted {
				if present, err = in.test(ctx, `test "$(python3 -c "`+ansibleVersion+`")" = `+quote(version), false); err != nil {
					return err
				}
			}
		}
		if !present {
			in.ui.Detail("Installing Ansible...")
			if err := installAnsible(ctx, in, a); err != nil {
				return err
			}
		}
	}
	found, err := in.test(ctx, "command -v "+quote(a.PlaybookCommand.V)+" >/dev/null", false)
	if err != nil {
		return err
	}
	if !found {
		return ErrAnsibleMissing.With("provisioner", label(in.p)).With("program", a.PlaybookCommand.V).
			With("where", "in the machine").With("advice", "Set install to true, or install it with a shell provisioner.")
	}
	if !wanted {
		return nil
	}
	current, err := installedVersion()
	if err != nil {
		return err
	}
	if current != version {
		return ErrAnsibleVersion.With("provisioner", label(in.p)).With("where", "in the machine").
			With("required", version).With("current", current)
	}
	return nil
}

// rpmManager is dnf where there is one.
func rpmManager(ctx context.Context, in inside) (string, error) {
	dnf, err := in.test(ctx, "command -v dnf >/dev/null", false)
	if dnf {
		return "dnf", err
	}
	return "yum", err
}

// installAnsible installs Ansible the way Vagrant does for the guest.
func installAnsible(ctx context.Context, in inside, a *config.Ansible) error {
	if a.InstallMode.V != "default" {
		return pipInstallAnsible(ctx, in, a)
	}
	const what = "install Ansible"
	switch guest.Family(in.t.Guest.Name()) {
	case guest.Alpine:
		return in.sudo(ctx, what, "apk add --update --no-cache python3 ansible", linkPython,
			"if [ ! -e /usr/bin/pip ]; then ln -sf pip3 /usr/bin/pip ; fi")
	case guest.Arch:
		return in.sudo(ctx, what, "pacman -Syy --noconfirm", "pacman -S --noconfirm ansible")
	case guest.Debian:
		return in.sudo(ctx, what, apt+"update -y -qq", ansibleApt+"ansible")
	case guest.Ubuntu:
		has, err := in.test(ctx, "command -v add-apt-repository >/dev/null", false)
		if err != nil {
			return err
		}
		if !has {
			if err := in.sudo(ctx, what, apt+"update -y -qq", ansibleApt+"software-properties-common"); err != nil {
				return err
			}
		}
		return in.sudo(ctx, what, "add-apt-repository ppa:ansible/ansible -y", apt+"update -y -qq", ansibleApt+"ansible")
	case guest.Fedora:
		manager, err := rpmManager(ctx, in)
		if err != nil {
			return err
		}
		return in.sudo(ctx, what, manager+" -y install ansible")
	case guest.RedHat, guest.CentOS, guest.Rocky, guest.Alma, guest.Amazon:
		return rpmInstallAnsible(ctx, in)
	case guest.SUSE:
		return in.sudo(ctx, what, "zypper --non-interactive --quiet install ansible")
	case guest.FreeBSD:
		// The name has the version of Python in it, which Vagrant wrote down once.
		return in.sudo(ctx, what, `pkg install -qy "$(pkg search -q -S name -L name '^py3[0-9]+-ansible$' | sort | tail -n 1)"`)
	}
	return ErrInstall.With("provisioner", label(in.p)).With("software", "Ansible").With("guest", in.t.Guest.Name()).
		With("supported", "alpine, arch, debian, ubuntu, fedora, redhat, centos, rocky, alma, amazon, suse and freebsd")
}

// rpmInstallAnsible installs from EPEL, which it adds when it is not there.
func rpmInstallAnsible(ctx context.Context, in inside) error {
	const what = "install Ansible"
	manager, err := rpmManager(ctx, in)
	if err != nil {
		return err
	}
	epel, err := in.test(ctx, manager+" repolist epel | grep -q epel", false)
	if err != nil {
		return err
	}
	if !epel {
		release, err := in.output(ctx, "read the release of the system", "rpm -E %dist", false)
		if err != nil {
			return err
		}
		major := elRelease.FindStringSubmatch(release)
		if major == nil {
			return ErrInstall.With("provisioner", label(in.p)).With("software", "Ansible").
				With("guest", in.t.Guest.Name()).With("supported", "Enterprise Linux systems that EPEL has packages for")
		}
		url := "https://dl.fedoraproject.org/pub/epel/epel-release-latest-" + major[1] + ".noarch.rpm"
		if err := in.sudo(ctx, "add EPEL", "rpm -i "+url); err != nil {
			return err
		}
	}
	return in.sudo(ctx, what, manager+" -y --enablerepo=epel install ansible")
}

// pipInstallAnsible sets pip up and installs with it: Ansible of the wanted
// version, or with "pip_args_only" just what pip_args says.
func pipInstallAnsible(ctx context.Context, in inside, a *config.Ansible) error {
	const what = "prepare pip"
	getPipNow := func() error {
		line := a.PipInstallCmd.V
		if line == "" {
			line = getPip
		}
		in.ui.Detail("Installing pip...")
		return in.execute(ctx, "install pip", line, false)
	}
	var err error
	switch name := in.t.Guest.Name(); guest.Family(name) {
	case guest.Alpine:
		err = in.sudo(ctx, what, "apk add --update --no-cache python3", linkPython,
			"apk add --update --no-cache --virtual .build-deps python3-dev libffi-dev openssl-dev build-base")
		if err == nil {
			err = getPipNow()
		}
	case guest.Arch:
		err = in.sudo(ctx, what, "pacman -Syy --noconfirm", "pacman -S --noconfirm base-devel curl git python")
		if err == nil {
			err = getPipNow()
		}
	case guest.Debian, guest.Ubuntu:
		if err = in.sudo(ctx, what, apt+"update -y -qq"); err != nil {
			return err
		}
		dev := "python-dev"
		newer, testErr := in.test(ctx, "apt-cache show python-dev-is-python3 >/dev/null", false)
		if testErr != nil {
			return testErr
		}
		if newer {
			dev = "python-dev-is-python3"
		}
		if err = in.sudo(ctx, what, ansibleApt+"build-essential curl git libssl-dev libffi-dev "+dev); err != nil {
			return err
		}
		if err = getPipNow(); err != nil {
			return err
		}
	case guest.Fedora:
		manager, failed := rpmManager(ctx, in)
		if failed != nil {
			return failed
		}
		err = in.sudo(ctx, what, manager+" install -y curl gcc gmp-devel libffi-devel openssl-devel "+
			"python-crypto python-devel python-dnf python-setuptools redhat-rpm-config")
		if err == nil {
			err = getPipNow()
		}
	case guest.RedHat, guest.CentOS, guest.Rocky, guest.Alma, guest.Amazon:
		err = rpmPreparePip(ctx, in, getPipNow)
	default:
		return ErrInstall.With("provisioner", label(in.p)).With("software", "Ansible with pip").With("guest", name).
			With("supported", "alpine, arch, debian, ubuntu, fedora, redhat, centos, rocky, alma and amazon")
	}
	if err != nil {
		return err
	}

	words := append([]string{"pip", "install"}, quoted(a.PipArgs.V)...)
	if a.InstallMode.V == "pip" {
		pkg := "ansible"
		if v := a.Version.V; v != "" && v != "latest" {
			pkg += "==" + v
		}
		words = append(words, "--upgrade", quote(pkg))
	}
	return in.sudo(ctx, "install with pip", strings.Join(words, " "))
}

func rpmPreparePip(ctx context.Context, in inside, getPipNow func() error) error {
	const what = "prepare pip"
	manager, err := rpmManager(ctx, in)
	if err != nil {
		return err
	}
	major := ". /etc/os-release\nMAJOR=$(echo $VERSION_ID | cut -d. -f1)\n"
	err = in.sudo(ctx, what, major+
		"if [ $MAJOR -ge 8 ]; then\n"+
		"  "+manager+" -y install curl gcc libffi-devel openssl-devel python3-cryptography python3-devel python3-setuptools\n"+
		"else\n"+
		"  "+manager+" -y install curl gcc libffi-devel openssl-devel python-crypto python-devel python-setuptools\n"+
		"fi\n"+
		"if [ $MAJOR -eq 8 ]; then alternatives --set python /usr/bin/python3; fi")
	if err != nil {
		return err
	}
	// pip comes with the packages of 8 and later.
	missing, err := in.test(ctx, "test ! -f /usr/bin/pip3", false)
	if err != nil {
		return err
	}
	if missing {
		if err := getPipNow(); err != nil {
			return err
		}
	}
	return in.sudo(ctx, what, major+"if [ $MAJOR -eq 8 ]; then alternatives --install /usr/bin/pip pip /usr/local/bin/pip 1; fi")
}
