// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package maintenance

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"strconv"
	"testing"
	"time"

	cosiv1alpha1 "github.com/cosi-project/runtime/api/v1alpha1"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/cosi-project/runtime/pkg/state/impl/inmem"
	"github.com/cosi-project/runtime/pkg/state/impl/namespaced"
	"github.com/cosi-project/runtime/pkg/state/protobuf/server"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/resources/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/protobuf/types/known/emptypb"
)

func port(t *testing.T, l net.Listener) string {
	t.Helper()

	return strconv.Itoa(l.Addr().(*net.TCPAddr).Port) //nolint:forcetypeassert
}

func TestReachPort(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)

	t.Run("listening", func(t *testing.T) {
		t.Parallel()

		l, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		t.Cleanup(func() { l.Close() }) //nolint:errcheck

		assert.NoError(t, reachPort(ctx, "127.0.0.1", port(t, l)))
	})

	t.Run("nothing listening", func(t *testing.T) {
		t.Parallel()

		l, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)

		closed := port(t, l)
		require.NoError(t, l.Close())

		assert.Error(t, reachPort(ctx, "127.0.0.1", closed))
	})

	t.Run("IPv6 literal", func(t *testing.T) {
		t.Parallel()

		l, err := net.Listen("tcp", "[::1]:0")
		if err != nil {
			t.Skipf("no IPv6 loopback: %v", err)
		}

		t.Cleanup(func() { l.Close() }) //nolint:errcheck

		assert.NoError(t, reachPort(ctx, "::1", port(t, l)))
	})
}

// talosAPI stands in for the machine service of a Talos node.
type talosAPI struct {
	machineapi.UnimplementedMachineServiceServer
}

func (talosAPI) Version(context.Context, *emptypb.Empty) (*machineapi.VersionResponse, error) {
	return &machineapi.VersionResponse{
		Messages: []*machineapi.Version{{Version: &machineapi.VersionInfo{Tag: "v1.14.4"}}},
	}, nil
}

func selfSigned(t *testing.T) tls.Certificate {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "maintenance-service.talos.dev"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}

	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)

	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// serveTalos starts a Talos API that asks its callers for clientAuth, and returns its address.
// With a stage it also serves the node's resources, holding a MachineStatus at that stage.
func serveTalos(t *testing.T, clientAuth tls.ClientAuthType, stage *runtime.MachineStage) string {
	t.Helper()

	s := grpc.NewServer(grpc.Creds(credentials.NewTLS(&tls.Config{
		Certificates: []tls.Certificate{selfSigned(t)},
		ClientAuth:   clientAuth,
		MinVersion:   tls.VersionTLS13,
	})))

	machineapi.RegisterMachineServiceServer(s, talosAPI{})

	if stage != nil {
		resources := state.WrapCore(namespaced.NewState(inmem.Build))

		status := runtime.NewMachineStatus()
		status.TypedSpec().Stage = *stage

		require.NoError(t, resources.Create(context.Background(), status))

		cosiv1alpha1.RegisterStateServer(s, server.NewState(resources))
	}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	go s.Serve(l) //nolint:errcheck

	t.Cleanup(s.Stop)

	return l.Addr().String()
}

func TestProbe(t *testing.T) {
	t.Parallel()

	maintenance, running := runtime.MachineStageMaintenance, runtime.MachineStageRunning

	for name, tc := range map[string]struct {
		clientAuth tls.ClientAuthType
		stage      *runtime.MachineStage

		in      bool
		wantErr bool
	}{
		"maintenance stage": {stage: &maintenance, in: true},
		"running stage":     {stage: &running},
		// A node that answers a caller without credentials at all is in maintenance mode; the
		// stage is a confirmation it may not offer.
		"no state served":      {in: true},
		"client cert demanded": {clientAuth: tls.RequireAnyClientCert, stage: &maintenance, wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			in, err := Probe(ctx, serveTalos(t, tc.clientAuth, tc.stage))

			assert.Equal(t, tc.in, in)
			assert.Equal(t, tc.wantErr, err != nil, "error: %v", err)
		})
	}
}

// Port 50000 need not be Talos. Whatever accepts the connection and then says nothing gets the
// caller's deadline and no more.
func TestProbeSilentListener(t *testing.T) {
	t.Parallel()

	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { l.Close() }) //nolint:errcheck

	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}

			t.Cleanup(func() { conn.Close() }) //nolint:errcheck
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	start := time.Now()
	in, err := Probe(ctx, l.Addr().String())

	assert.False(t, in)
	assert.Error(t, err)
	assert.Less(t, time.Since(start), 2*time.Second)
}
