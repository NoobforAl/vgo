// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package driver

import "context"

// AddShare adds a permanent shared folder to a machine that is powered off.
func (d *Driver) AddShare(ctx context.Context, uuid, name, hostPath string) error {
	_, err := d.retry(ctx, "sharedfolder", "add", uuid, "--name", name, "--hostpath", hostPath)
	return err
}

// RemoveShare removes a permanent shared folder.
func (d *Driver) RemoveShare(ctx context.Context, uuid, name string) error {
	_, err := d.retry(ctx, "sharedfolder", "remove", uuid, "--name", name)
	return err
}

// SetExtraData stores a setting of the machine. An empty value removes it.
func (d *Driver) SetExtraData(ctx context.Context, uuid, key, value string) error {
	args := []string{"setextradata", uuid, key}
	if value != "" {
		args = append(args, value)
	}
	_, err := d.retry(ctx, args...)
	return err
}
