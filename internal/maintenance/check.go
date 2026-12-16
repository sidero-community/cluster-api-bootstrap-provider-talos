// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

// Package maintenance tells a Talos node that waits in maintenance mode, without a machine
// configuration, from one that is configured or that cannot be reached.
//
// It only observes. Nothing here writes to a node.
package maintenance

import (
	"context"
	"time"
)

// State is what a node's Talos API tells about the node.
type State int

const (
	// Unreachable is a node none of whose addresses accepts a connection on the Talos API
	// port: powered off, still installing, or behind a network that does not lead to it.
	Unreachable State = iota

	// Configured is a node whose Talos API answers a caller holding the cluster's credentials.
	Configured

	// Maintenance is a node that refuses those credentials, answers a caller without any, and
	// is in maintenance mode: it has no machine configuration.
	Maintenance

	// Unknown is a node that can be reached and is neither of the above, such as one that is
	// rebooting, or something that is not Talos at all.
	Unknown
)

// DefaultStepTimeout bounds each step of a check.
const DefaultStepTimeout = 5 * time.Second

// Checker decides a node's State from three observations, made in a fixed order so that the
// maintenance probe is a last resort: it is only made for a node that can be reached and
// whose authenticated API does not work.
type Checker struct {
	// Reach reports whether anything accepts a connection on the Talos API port of address.
	Reach func(ctx context.Context, address string) error

	// Authenticated makes a call to the Talos API of address with the cluster's credentials.
	Authenticated func(ctx context.Context, address string) error

	// Maintenance reports whether the Talos API of address answers a caller without
	// credentials as a node in maintenance mode does.
	Maintenance func(ctx context.Context, address string) (bool, error)

	// Timeout bounds each of the calls above. Zero means DefaultStepTimeout.
	Timeout time.Duration
}

// Check returns the state of the node behind addresses, and the address it was observed at.
//
// The addresses are tried in order until one can be reached; that one is asked everything
// else. A node that answers the authenticated call is Configured whatever else it would say.
func (c Checker) Check(ctx context.Context, addresses []string) (State, string) {
	address, ok := c.reachable(ctx, addresses)
	if !ok {
		return Unreachable, ""
	}

	if c.step(ctx, func(ctx context.Context) error { return c.Authenticated(ctx, address) }) == nil {
		return Configured, address
	}

	inMaintenance := false

	// An error from the probe is an answer too: the node did not say it is in maintenance mode.
	_ = c.step(ctx, func(ctx context.Context) (err error) { //nolint:errcheck
		inMaintenance, err = c.Maintenance(ctx, address)

		return err
	})

	if inMaintenance {
		return Maintenance, address
	}

	return Unknown, address
}

func (c Checker) reachable(ctx context.Context, addresses []string) (string, bool) {
	for _, address := range addresses {
		if c.step(ctx, func(ctx context.Context) error { return c.Reach(ctx, address) }) == nil {
			return address, true
		}
	}

	return "", false
}

// step runs one observation under its own deadline.
func (c Checker) step(ctx context.Context, call func(context.Context) error) error {
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultStepTimeout
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	return call(ctx)
}
