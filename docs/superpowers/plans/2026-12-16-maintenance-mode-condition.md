# Maintenance Mode Condition Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** CABPT reports a Machine whose Talos node sits in maintenance mode, and makes the Machine's bootstrap data secret carry the real provider ID so it can be applied as it is.

**Architecture:** A new TalosConfig condition `NodeConfigured` counts toward `Ready`, which Cluster API mirrors onto the Machine as `BootstrapConfigReady`. It is set on the path a ready, Machine-owned config takes through `Reconcile`, from a three-step check (reach, authenticated call, unauthenticated probe) that lives in a small package of its own. The same path corrects the `PROVIDER_ID` placeholder in the bootstrap data secret once `Machine.spec.providerID` exists; regenerated secrets are written already substituted.

**Tech Stack:** Go, controller-runtime (fake client in tests), Cluster API v1.14.3 `util/conditions`, Talos machinery v1.14.5 client, cosi-project/runtime, testify.

**Spec:** `docs/design/2026-12-16-maintenance-mode-condition.md`

## Global Constraints

- Work only in `/home/appkins/src/sidero-community/cluster-api-bootstrap-provider-talos.maintenance`, branch `feat/maintenance-mode-condition` (off `release/v0.12`). Another session uses the checkout without the `.maintenance` suffix: do not touch it.
- Nothing is ever written to a node. The unauthenticated client makes reads only (`Version`, one COSI get).
- Condition: type `NodeConfigured`, status `False`, reason `MaintenanceMode`. It is never set to `True`; it is deleted when the state is not detected.
- Message, exactly: `Talos at %s is in maintenance mode: it has no machine configuration. Apply Secret %s (key "value") with talosctl apply-config --insecure, or delete the Machine to re-provision it.` with the address and the bootstrap data secret name.
- Check order: reach (TCP, port 50000) → authenticated `Version` → unauthenticated probe. Each step bounded at 5 seconds. Requeue after 1 minute while a TalosConfig is eligible.
- Eligible: owned by a Machine (not a MachinePool), data secret created, Machine not being deleted, at least one address from `inplace.MachineAddresses`, Machine condition `NodeReady` not True.
- Flag `--enable-maintenance-mode-detection`, default `true`. The provider ID correction runs regardless of the flag.
- A MachinePool's secret keeps the placeholder. A secret is never rewritten when the substitution changes nothing. The hash and installer image annotations on the secret are never touched by the correction.
- No new RBAC and no CRD change: no `+kubebuilder` marker and no API type is added, only constants.
- Tests: `KUBEBUILDER_ASSETS=$HOME/.local/share/kubebuilder-envtest/k8s/1.37.0-linux-amd64 go test $(go list ./... | grep -v internal/integration)`. `internal/integration` needs a Talos cluster and is not run.
- Commits: conventional subject (`feat(...)`, `docs: ...`), body explains why, as in `git log`.

## Review Focus

1. An address that swallows packets (powered-off node): the check must give up after the step bound per address, not hold a reconcile worker. → Task 3, `TestCheckBoundsEachStep`.
2. A Machine with several addresses where the first is dead: the check must move on to the next one. → Task 3, `TestCheck` case "second address answers".
3. Something that is not Talos listening on port 50000, or a listener that accepts and never speaks: the probe must answer "not maintenance" by its deadline. → Task 3, `TestProbe` case "silent listener".
4. The cluster's talosconfig secret missing or unreadable while the node is in maintenance mode: the authenticated step must count as failed, so the probe still runs. → Task 4, `TestNodeCheckerAuthenticatedStep`.
5. A ready config whose bootstrap data secret is gone or has no `value` key: the correction must not fail the reconcile. → Task 2, `TestReadyMachineToleratesAnUnusableSecret`.

---

### Task 1: Substitute a known provider ID when the secret is written

**Files:**
- Modify: `internal/inplace/updatemachine.go` (next to `WithProviderID`, ~line 440)
- Test: `internal/inplace/updatemachine_test.go`
- Modify: `controllers/secrets.go` (`writeBootstrapData`, ~line 206)
- Test: `controllers/secrets_test.go`

**Interfaces:**
- Produces: `inplace.ReplaceProviderID(data []byte, providerID string) []byte`; `ownerProviderID(owner *configowner.ConfigOwner) string` in `controllers/secrets.go`.

- [ ] **Step 1: Write the failing test** in `internal/inplace/updatemachine_test.go`

```go
func TestReplaceProviderID(t *testing.T) {
	data := []byte("provider-id: PROVIDER_ID\nproviderID: PROVIDER_ID\n")

	assert.Equal(t, "provider-id: tinkerbell://ns/hw\nproviderID: tinkerbell://ns/hw\n",
		string(ReplaceProviderID(data, "tinkerbell://ns/hw")))
	assert.Equal(t, string(data), string(ReplaceProviderID(data, "")), "no provider ID yet")
	assert.Equal(t, "a: b\n", string(ReplaceProviderID([]byte("a: b\n"), "tinkerbell://ns/hw")), "no placeholder")
}
```

- [ ] **Step 2: Run it** — `go test ./internal/inplace/ -run TestReplaceProviderID` → FAIL, `undefined: ReplaceProviderID`.

- [ ] **Step 3: Implement `ReplaceProviderID`** and make `WithProviderID` call it for the replacement, keeping its error for a placeholder without a provider ID.

- [ ] **Step 4: Run** `go test ./internal/inplace/` → PASS.

- [ ] **Step 5: Write the failing tests** in `controllers/secrets_test.go`. `newSecretsScope` returns a scope whose `ConfigOwner` is an unstructured Machine; set the provider ID on it with `unstructured.SetNestedField(scope.ConfigOwner.Object, "tinkerbell://default/hw-1", "spec", "providerID")`.

```go
func TestWriteBootstrapData_SubstitutesAKnownProviderID(t *testing.T)
// in-place scope, existing secret existingSecret("providerID: PROVIDER_ID\n", "old"), owner has the provider ID;
// writeBootstrapData(ctx, scope, []byte("providerID: PROVIDER_ID\n"), "new", "")
// → readSecret(...).Data["value"] == "providerID: tinkerbell://default/hw-1\n"
//   and Annotations[InPlaceConfigHashAnnotation] == "new" (the UpdateMachine hook judges freshness by it)

func TestWriteBootstrapData_KeepsThePlaceholderWithoutAProviderID(t *testing.T)
// no existing secret, owner without provider ID → value == "providerID: PROVIDER_ID\n"

func TestWriteBootstrapData_KeepsThePlaceholderForAMachinePool(t *testing.T)
// scope.ConfigOwner.SetKind("MachinePool"), spec.providerID set anyway → value == "providerID: PROVIDER_ID\n"
```

- [ ] **Step 6: Run** `go test ./controllers/ -run TestWriteBootstrapData` → the first new test FAILS on the value.

- [ ] **Step 7: Implement.** `ownerProviderID` returns `""` for a MachinePool and `spec.providerID` of the unstructured owner otherwise. `writeBootstrapData` passes `data` through `inplace.ReplaceProviderID(data, ownerProviderID(scope.ConfigOwner))` before either the create or the regenerate branch uses it.

- [ ] **Step 8: Run** `go test ./controllers/ -run TestWriteBootstrapData` → PASS (all nine).

- [ ] **Step 9: Commit**

```bash
git add internal/inplace/updatemachine.go internal/inplace/updatemachine_test.go controllers/secrets.go controllers/secrets_test.go
git commit -m "feat: write the bootstrap data secret with a known provider ID"
```

---

### Task 2: Correct the secret of a ready Machine config

**Files:**
- Create: `controllers/ready_machine.go`
- Modify: `controllers/talosconfig_controller.go` (end of the ready-config branch, ~lines 317-322)
- Test: `controllers/ready_machine_test.go`

**Interfaces:**
- Consumes: `inplace.ReplaceProviderID` (Task 1).
- Produces:
  - `func (r *TalosConfigReconciler) reconcileReadyMachine(ctx context.Context, log logr.Logger, scope *TalosConfigScope) (ctrl.Result, error)` — returns the zero result in this task.
  - `func (r *TalosConfigReconciler) correctBootstrapDataProviderID(ctx context.Context, scope *TalosConfigScope, machine *capiv1.Machine) error`
  - Test fixture, reused by Task 4:
    ```go
    type readyOption func(machine *capiv1.Machine, config *bootstrapv1beta1.TalosConfig, secret *corev1.Secret)
    func newReadyFixture(t *testing.T, opts ...readyOption) *readyFixture
    func (f *readyFixture) reconcile(t *testing.T) ctrl.Result
    func (f *readyFixture) config(t *testing.T) *bootstrapv1beta1.TalosConfig
    func (f *readyFixture) secret(t *testing.T) *corev1.Secret
    func (f *readyFixture) updateMachine(t *testing.T, mutate func(*capiv1.Machine))
    func withProviderID(id string) readyOption
    func withSecretValue(value string) readyOption
    ```
    Model it on `newResetFixture` in `controllers/reset_on_delete_test.go`: cluster `testClusterName`, Machine and TalosConfig `machine-1` (worker, `DataSecretCreated`, `DataSecretName: "machine-1-bootstrap-data"`), Machine address `10.0.0.5`, and a Secret `machine-1-bootstrap-data` with `value: "providerID: PROVIDER_ID\n"` and annotation `InPlaceConfigHashAnnotation: "hash-1"`. A `nil` secret after the options means none is created.

- [ ] **Step 1: Write the failing tests** in `controllers/ready_machine_test.go`

```go
func TestReadyMachineSecretGetsTheProviderID(t *testing.T) {
	f := newReadyFixture(t, withProviderID("tinkerbell://default/hw-1"))

	assert.Zero(t, f.reconcile(t))

	secret := f.secret(t)
	assert.Equal(t, "providerID: tinkerbell://default/hw-1\n", string(secret.Data["value"]))
	assert.Equal(t, "hash-1", secret.Annotations[bootstrapv1beta1.InPlaceConfigHashAnnotation])
}

func TestReadyMachineSecretKeepsThePlaceholderWithoutAProviderID(t *testing.T)
// no provider ID → value still "providerID: PROVIDER_ID\n"

func TestReadyMachineSecretIsNotRewrittenWithoutThePlaceholder(t *testing.T)
// withProviderID(...) + withSecretValue("providerID: tinkerbell://default/hw-1\n")
// → ResourceVersion before == ResourceVersion after reconcile

func TestReadyMachineSecretFollowsAProviderIDThatAppearsLater(t *testing.T)
// reconcile without provider ID, then f.updateMachine sets spec.providerID, reconcile again → substituted

func TestReadyMachineToleratesAnUnusableSecret(t *testing.T)
// table: secret removed (option sets it nil); secret with Data {"other": "x"} — both with a provider ID
// → reconcile returns no error and the zero result

func TestReadyMachinePoolSecretKeepsThePlaceholder(t *testing.T)
// the pool fixture of machinepool_inplace_test.go (newFixture) with MachinePoolInPlaceUpdates off and
// "PROVIDER_ID" in its rendered secret → unchanged after reconcile
```

- [ ] **Step 2: Run** `go test ./controllers/ -run TestReadyMachine` → `TestReadyMachineSecretGetsTheProviderID` FAILS on the value.

- [ ] **Step 3: Implement.**
  - `reconcileReadyMachine`: zero result for an owner that is a MachinePool or not of kind `Machine`; otherwise convert `scope.ConfigOwner.Object` to a `capiv1.Machine` (`runtime.DefaultUnstructuredConverter`), call `correctBootstrapDataProviderID`, return the zero result.
  - `correctBootstrapDataProviderID`: nothing to do without `machine.Spec.ProviderID`, when the secret named `scope.Config.Status.DataSecretName` is not found, or when `ReplaceProviderID` leaves `Data["value"]` unchanged. Otherwise patch `Data["value"]` alone with `client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})`.
  - In `Reconcile`, the ready-config branch ends:
    ```go
    if err != nil {
    	return ctrl.Result{}, err
    }

    if poolUpdate {
    	return r.reconcileMachinePool(ctx, log, tcScope)
    }

    return r.reconcileReadyMachine(ctx, log, tcScope)
    ```

- [ ] **Step 4: Run** `go test ./controllers/` → PASS, including the existing suites.

- [ ] **Step 5: Commit**

```bash
git add controllers/ready_machine.go controllers/ready_machine_test.go controllers/talosconfig_controller.go
git commit -m "feat: keep a Machine's bootstrap data secret free of the PROVIDER_ID placeholder"
```

---

### Task 3: The node check

**Files:**
- Create: `internal/maintenance/check.go`, `internal/maintenance/talos.go`
- Test: `internal/maintenance/check_test.go`, `internal/maintenance/talos_test.go`

**Interfaces:**
- Produces:
  ```go
  package maintenance

  type State int

  const (
  	Unreachable State = iota // no address accepts a connection on the Talos API port
  	Configured               // the authenticated Talos API answers
  	Maintenance              // only a caller without credentials is answered, by a node in maintenance mode
  	Unknown                  // reachable, and neither of the above
  )

  const DefaultStepTimeout = 5 * time.Second

  type Checker struct {
  	Reach         func(ctx context.Context, address string) error
  	Authenticated func(ctx context.Context, address string) error
  	Maintenance   func(ctx context.Context, address string) (bool, error)
  	Timeout       time.Duration // per step; zero means DefaultStepTimeout
  }

  func (c Checker) Check(ctx context.Context, addresses []string) (State, string)

  func Reach(ctx context.Context, address string) error          // TCP to constants.ApidPort
  func Probe(ctx context.Context, address string) (bool, error)  // address may carry a port
  ```

- [ ] **Step 1: Write the failing tests** in `check_test.go`

```go
func TestCheck(t *testing.T)
// table; fakes record the addresses they were called with.
// "unreachable":            Reach fails for every address            → Unreachable, "";  Authenticated and Maintenance never called
// "configured":             Reach ok, Authenticated nil              → Configured, "10.0.0.5"; Maintenance never called
// "maintenance":            Authenticated errors, Maintenance true   → Maintenance, "10.0.0.5"
// "probe refused":          Authenticated errors, Maintenance false+error → Unknown, "10.0.0.5"
// "answers, not maintenance": Authenticated errors, Maintenance false, nil → Unknown, "10.0.0.5"
// "second address answers": addresses {"10.0.0.1","10.0.0.2"}, Reach fails for the first
//                           → Configured, "10.0.0.2"; Authenticated called with "10.0.0.2" only
// "no addresses":           nil → Unreachable, ""

func TestCheckBoundsEachStep(t *testing.T) {
	c := Checker{Timeout: 50 * time.Millisecond, Reach: func(ctx context.Context, _ string) error {
		<-ctx.Done()
		return ctx.Err()
	}}

	start := time.Now()
	state, _ := c.Check(context.Background(), []string{"10.0.0.1", "10.0.0.2"})

	assert.Equal(t, Unreachable, state)
	assert.Less(t, time.Since(start), time.Second)
}
```

- [ ] **Step 2: Run** `go test ./internal/maintenance/` → FAIL, package does not compile.

- [ ] **Step 3: Implement `Check`.** Addresses are tried in order with `Reach`; the first that answers is the address everything else uses, none means `Unreachable`. Then `Authenticated`: nil means `Configured`. Then `Maintenance`: true means `Maintenance`, anything else `Unknown`. Every call gets its own child context with the timeout.

- [ ] **Step 4: Run** `go test ./internal/maintenance/ -run TestCheck` → PASS.

- [ ] **Step 5: Write the failing tests** in `talos_test.go`. The test server is a gRPC server on `127.0.0.1:0` with a self-signed certificate, serving `machine.MachineService` `Version` (embed `machine.UnimplementedMachineServiceServer`) and, where the case says so, an in-memory COSI state (`cosi-project/runtime` `inmem` state behind `pkg/state/protobuf/server`) holding one `runtime.MachineStatus`.

```go
func TestReachPort(t *testing.T)
// reachPort(ctx, "127.0.0.1", <listener port>) → nil; a port nothing listens on → error;
// "::1" with a listener on [::1] → nil (skip when the host has no IPv6 loopback)

func TestProbe(t *testing.T)
// "maintenance stage":   no client auth, MachineStatus stage MachineStageMaintenance → true, nil
// "running stage":       no client auth, MachineStatus stage MachineStageRunning     → false, nil
// "no state served":     no client auth, Version only                                → true, nil
// "client cert demanded": tls.RequireAnyClientCert                                   → false, error
// "silent listener":     plain TCP listener that accepts and never writes, ctx with a 300ms deadline
//                         → false, error, returned in under 2 seconds
```

- [ ] **Step 6: Run** `go test ./internal/maintenance/ -run 'TestReachPort|TestProbe'` → FAIL, undefined.

- [ ] **Step 7: Implement.**
  - `Reach` calls an unexported `reachPort(ctx context.Context, address, port string) error` with `strconv.Itoa(constants.ApidPort)`; it dials `net.JoinHostPort(address, port)` and closes the connection.
  - `Probe` opens `client.New(ctx, client.WithMaintenanceMode(address, nil))`, closes it on return, and requires `Version` to answer (error → `false, err`). Then it reads `runtime.MachineStatus` (`safe.StateGet` with `runtime.NewMachineStatus().Metadata()` on the client's `COSI`): a read error → `true, nil`; stage `runtime.MachineStageMaintenance` → `true, nil`; any other stage → `false, nil`.

- [ ] **Step 8: Run** `go test ./internal/maintenance/` → PASS.

- [ ] **Step 9: Commit**

```bash
git add internal/maintenance
git commit -m "feat: tell a node in maintenance mode from one that is configured or away"
```

---

### Task 4: Report the state on the TalosConfig

**Files:**
- Modify: `api/v1beta1/conditions.go`
- Modify: `controllers/talosconfig_controller.go` (reconciler fields ~line 64; the deferred summary and owned conditions ~lines 176-195)
- Create: `controllers/node_configured.go`
- Modify: `controllers/ready_machine.go`
- Modify: `main.go` (flag next to `--enable-machine-pool-in-place-updates`; reconciler literal ~line 200)
- Test: `controllers/node_configured_test.go`

**Interfaces:**
- Consumes: `maintenance.Checker`, `maintenance.State`, `maintenance.Reach`, `maintenance.Probe` (Task 3); `reconcileReadyMachine` and the `readyFixture` (Task 2); `r.nodeClientFactory()` (`controllers/machinepool_inplace.go`).
- Produces:
  ```go
  // api/v1beta1
  NodeConfiguredCondition             = "NodeConfigured"
  NodeConfiguredMaintenanceModeReason = "MaintenanceMode"

  // controllers
  type NodeCheckFunc func(ctx context.Context, clusterKey types.NamespacedName, addresses []string) (maintenance.State, string)

  // on TalosConfigReconciler
  MaintenanceModeDetection bool
  NodeCheck                NodeCheckFunc // nil: nodeChecker(clusterKey).Check

  func (r *TalosConfigReconciler) nodeChecker(clusterKey types.NamespacedName) maintenance.Checker
  func (r *TalosConfigReconciler) reconcileNodeConfigured(ctx context.Context, log logr.Logger, scope *TalosConfigScope, machine *capiv1.Machine) ctrl.Result

  const nodeConfiguredRecheck = time.Minute
  ```
  The fixture gains `state maintenance.State` and `checks int`; `newReadyFixture` sets `MaintenanceModeDetection: true` and a `NodeCheck` that counts calls and returns `f.state, "10.0.0.5"`. Its default state is `maintenance.Configured`.

- [ ] **Step 1: Write the failing tests** in `controllers/node_configured_test.go`

```go
func TestNodeInMaintenanceModeIsReported(t *testing.T) {
	f := newReadyFixture(t)
	f.state = maintenance.Maintenance

	assert.Equal(t, time.Minute, f.reconcile(t).RequeueAfter)

	config := f.config(t)
	cond := conditions.Get(config, bootstrapv1beta1.NodeConfiguredCondition)
	require.NotNil(t, cond)
	assert.Equal(t, metav1.ConditionFalse, cond.Status)
	assert.Equal(t, "MaintenanceMode", cond.Reason)
	assert.Equal(t, `Talos at 10.0.0.5 is in maintenance mode: it has no machine configuration. `+
		`Apply Secret machine-1-bootstrap-data (key "value") with talosctl apply-config --insecure, `+
		`or delete the Machine to re-provision it.`, cond.Message)
	assert.True(t, conditions.IsFalse(config, bootstrapv1beta1.TalosConfigReadyCondition))
}

func TestNodeConfiguredClears(t *testing.T)
// each case first reconciles with state Maintenance, then changes one thing and reconciles again;
// after it: no NodeConfigured condition and Ready True.
// "configured" (state Configured), "unreachable", "unknown",
// "node ready" (updateMachine sets condition NodeReady True),
// "machine deleting" (finalizer + Delete), "detection off" (f.reconciler.MaintenanceModeDetection = false)

func TestNodeCheckIsSkipped(t *testing.T)
// "node ready", "no addresses", "machine deleting", "detection off", from a fresh fixture:
// f.checks == 0, the zero result, no NodeConfigured condition, Ready True

func TestNodeCheckRunsWhileTheNodeIsNotReady(t *testing.T)
// fresh fixture, state Configured → f.checks == 1, RequeueAfter time.Minute, no condition, Ready True

func TestMachinePoolConfigIsNotChecked(t *testing.T)
// pool fixture (newFixture) with MachinePoolInPlaceUpdates off, MaintenanceModeDetection on and a
// NodeCheck that fails the test when called → no NodeConfigured condition

func TestNodeCheckerAuthenticatedStep(t *testing.T)
// c := f.reconciler.nodeChecker(key) with f.reconciler.NodeClientFactory replaced:
// factory returns an error → c.Authenticated errors; node whose Version errors → errors; Version answers → nil
```

- [ ] **Step 2: Run** `go test ./controllers/ -run 'TestNode|TestMachinePoolConfigIsNotChecked'` → FAIL, undefined names.

- [ ] **Step 3: Add the condition and the reconciler fields.** Constants in `api/v1beta1/conditions.go` with comments in the file's style. In the deferred patch of `Reconcile`, the summary becomes `ForConditionTypes{DataSecretAvailableCondition, NodeConfiguredCondition}` with `conditions.IgnoreTypesIfMissing{NodeConfiguredCondition}`, the owned conditions gain `NodeConfiguredCondition`, and the comment above says why the new condition is in and why it only counts when present.

- [ ] **Step 4: Implement `controllers/node_configured.go`.**
  - `nodeChecker`: `maintenance.Checker{Reach: maintenance.Reach, Maintenance: maintenance.Probe}` with `Authenticated` opening `r.nodeClientFactory()(ctx, clusterKey, []string{address})`, calling `Version` and closing the client; a factory error is returned as it is.
  - `reconcileNodeConfigured`: not eligible (Global Constraints, plus the flag) → `conditions.Delete` and the zero result. Eligible → run `r.NodeCheck` or `nodeChecker(...).Check`; `maintenance.Maintenance` sets the condition with the exact message, every other state deletes it; return `ctrl.Result{RequeueAfter: nodeConfiguredRecheck}`. Log the state at info level only when it sets or clears the condition.
  - `reconcileReadyMachine` returns `r.reconcileNodeConfigured(...)` after the provider ID correction succeeded.

- [ ] **Step 5: Wire the flag** in `main.go`: `--enable-maintenance-mode-detection`, default `true`, help text saying what is probed, that nothing is written to the node, and that `false` removes the condition; pass it as `MaintenanceModeDetection`.

- [ ] **Step 6: Run** the full suite from Global Constraints → PASS; the suites that existed before this plan pass unchanged, which is what pins `Ready` for configs that are still bootstrapping. `go vet ./...` clean. `git diff release/v0.12 -- api/ controllers/ | grep -c '^+.*+kubebuilder'` → `0`, so nothing under `config/` needs regenerating.

- [ ] **Step 7: Commit**

```bash
git add api/v1beta1/conditions.go controllers/ main.go
git commit -m "feat: report a node that sits in Talos maintenance mode"
```

---

### Task 5: Documentation and release note

**Files:**
- Modify: `README.md` (`### Operation`, ~line 265; new section before `### Limitations`)
- Modify: `hack/release.toml`

- [ ] **Step 1: README.** In `### Operation`, add `NodeConfigured` to the list of conditions (present only as `False`, reason `MaintenanceMode`). Add `### Nodes in maintenance mode` before `### Limitations`, covering, in this order:
  - what it means: the node has no machine configuration; the Machine shows `BootstrapConfigReady=False` and `Ready=False`;
  - when CABPT looks: a Machine without a Ready Node, once a minute, and only after the authenticated Talos API failed on a node that can be reached;
  - the way out, as a command:
    ```shell
    kubectl get secret <machine>-bootstrap-data -o jsonpath='{.data.value}' | base64 -d \
      | talosctl apply-config --insecure --nodes <address> --file /dev/stdin
    ```
    with the sentence that the secret carries the Machine's provider ID once the Machine has one, so it is applied as it is;
  - the alternative: delete the Machine, and a `MachineHealthCheck` example that does it through the Node (`unhealthyNodeConditions` on `Ready` `Unknown` and `False`; field names checked against the Cluster API v1.14 `v1beta2` types);
  - the limits: the address is not verified to be that machine; a node still retrying `talos.config=` is not in maintenance mode and is not reported; MachinePools are not covered;
  - `--enable-maintenance-mode-detection=false` to turn it off.

- [ ] **Step 2: Release note.** In `hack/release.toml` add `[notes.d-maintenance-mode]` titled `Nodes in maintenance mode`, written like its neighbours (what was wrong, what CABPT does now, the flag, the provider ID in the secret), and rename the dependencies section key to `e-deps`.

- [ ] **Step 3: Verify** `python3 -c "import tomllib; print(list(tomllib.load(open('hack/release.toml','rb'))['notes']))"` → lists `d-maintenance-mode` and `e-deps`.

- [ ] **Step 4: Commit**

```bash
git add README.md hack/release.toml
git commit -m "docs: nodes in maintenance mode"
```
