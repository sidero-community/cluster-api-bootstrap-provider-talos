// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package maintenance

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// calls records the addresses each step was asked about.
type calls struct {
	reach, authenticated, maintenance []string
}

// The maintenance probe is a last resort: it is only made for a node that can be reached and
// whose authenticated API did not answer.
func TestCheck(t *testing.T) {
	t.Parallel()

	errStep := errors.New("no")

	for name, tc := range map[string]struct {
		addresses []string
		reachable map[string]bool
		authErr   error
		probe     bool
		probeErr  error

		state   State
		address string
		want    calls
	}{
		"unreachable": {
			addresses: []string{"10.0.0.5"},
			state:     Unreachable,
			want:      calls{reach: []string{"10.0.0.5"}},
		},
		"configured": {
			addresses: []string{"10.0.0.5"},
			reachable: map[string]bool{"10.0.0.5": true},
			state:     Configured, address: "10.0.0.5",
			want: calls{reach: []string{"10.0.0.5"}, authenticated: []string{"10.0.0.5"}},
		},
		"maintenance": {
			addresses: []string{"10.0.0.5"},
			reachable: map[string]bool{"10.0.0.5": true},
			authErr:   errStep, probe: true,
			state: Maintenance, address: "10.0.0.5",
			want: calls{reach: []string{"10.0.0.5"}, authenticated: []string{"10.0.0.5"}, maintenance: []string{"10.0.0.5"}},
		},
		"probe refused": {
			addresses: []string{"10.0.0.5"},
			reachable: map[string]bool{"10.0.0.5": true},
			authErr:   errStep, probeErr: errStep,
			state: Unknown, address: "10.0.0.5",
			want: calls{reach: []string{"10.0.0.5"}, authenticated: []string{"10.0.0.5"}, maintenance: []string{"10.0.0.5"}},
		},
		"answers, not maintenance": {
			addresses: []string{"10.0.0.5"},
			reachable: map[string]bool{"10.0.0.5": true},
			authErr:   errStep,
			state:     Unknown, address: "10.0.0.5",
			want: calls{reach: []string{"10.0.0.5"}, authenticated: []string{"10.0.0.5"}, maintenance: []string{"10.0.0.5"}},
		},
		"second address answers": {
			addresses: []string{"10.0.0.1", "10.0.0.2"},
			reachable: map[string]bool{"10.0.0.2": true},
			state:     Configured, address: "10.0.0.2",
			want: calls{reach: []string{"10.0.0.1", "10.0.0.2"}, authenticated: []string{"10.0.0.2"}},
		},
		"no addresses": {
			state: Unreachable,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got calls

			c := Checker{
				Reach: func(_ context.Context, address string) error {
					got.reach = append(got.reach, address)

					if tc.reachable[address] {
						return nil
					}

					return errStep
				},
				Authenticated: func(_ context.Context, address string) error {
					got.authenticated = append(got.authenticated, address)

					return tc.authErr
				},
				Maintenance: func(_ context.Context, address string) (bool, error) {
					got.maintenance = append(got.maintenance, address)

					return tc.probe, tc.probeErr
				},
			}

			state, address := c.Check(context.Background(), tc.addresses)

			assert.Equal(t, tc.state, state)
			assert.Equal(t, tc.address, address)
			assert.Equal(t, tc.want, got)
		})
	}
}

// An address that swallows packets, a powered-off node for one, costs the step bound and no
// more, however long the caller's own context lives.
func TestCheckBoundsEachStep(t *testing.T) {
	t.Parallel()

	c := Checker{Timeout: 50 * time.Millisecond, Reach: func(ctx context.Context, _ string) error {
		<-ctx.Done()

		return ctx.Err()
	}}

	start := time.Now()
	state, _ := c.Check(context.Background(), []string{"10.0.0.1", "10.0.0.2"})

	assert.Equal(t, Unreachable, state)
	assert.Less(t, time.Since(start), time.Second)
}
