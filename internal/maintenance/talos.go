// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package maintenance

import (
	"context"
	"net"
	"strconv"

	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/machinery/resources/runtime"
)

// Reach reports whether anything accepts a connection on the Talos API port of address.
func Reach(ctx context.Context, address string) error {
	return reachPort(ctx, address, strconv.Itoa(constants.ApidPort))
}

func reachPort(ctx context.Context, address, port string) error {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(address, port))
	if err != nil {
		return err
	}

	return conn.Close()
}

// Probe asks the Talos API at address whether the node is in maintenance mode, the way
// `talosctl --insecure` would: without credentials, and without verifying who answers.
//
// Only a node in maintenance mode answers such a caller, so an answer to Version is the evidence.
// The machine stage is a confirmation on top of it: a node that reports another stage is not in
// maintenance mode, and one that does not report its stage at all is taken at its word.
//
// An error means nothing answered the way the Talos API does, which tells nothing about the node.
func Probe(ctx context.Context, address string) (bool, error) {
	c, err := client.New(ctx, client.WithMaintenanceMode(address, nil))
	if err != nil {
		return false, err
	}

	defer c.Close() //nolint:errcheck

	if _, err = c.Version(ctx); err != nil {
		return false, err
	}

	status, err := safe.StateGet[*runtime.MachineStatus](ctx, c.COSI, runtime.NewMachineStatus().Metadata())
	if err != nil {
		return true, nil //nolint:nilerr
	}

	return status.TypedSpec().Stage == runtime.MachineStageMaintenance, nil
}
