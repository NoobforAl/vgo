// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package core

import "github.com/NoobforAl/vgo/internal/action"

// PackageRequest is the box that "package" writes. Every path is absolute.
type PackageRequest struct {
	// Output is the box file to write. It must not exist.
	Output string
	// Include are the files and directories the user adds to the box.
	Include []PackageFile
	// Info is an info.json to put into the box, or "".
	Info string
	// Vagrantfile is a Vagrantfile to put into the box, or "".
	Vagrantfile string
}

// PackageFile is one thing added to a box.
type PackageFile struct {
	Source string
	// Dest is where it goes under the "include" directory of the box.
	Dest string
}

// PackageKey carries the PackageRequest of a "package" action.
var PackageKey = action.NewKey[PackageRequest]()
