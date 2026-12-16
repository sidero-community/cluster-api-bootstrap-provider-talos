# Reporting a node that sits in Talos maintenance mode

Date: 2026-12-16. Status: approved design, implemented; see [After the review](#after-the-review) for where the code departs from it.

## Intent

A Talos node that has no machine configuration waits in maintenance mode. Nothing in Cluster API
says so: the Machine only shows a Node that is missing or not Ready, and `talosctl` against the
node fails with a TLS error. The operator finds out at the console. A manual change (a reset, a
wiped STATE partition) is enough to put a provisioned machine there, and the only ways out are
`talosctl apply-config --insecure` or re-provisioning.

CABPT reports the state on the Machine. It does not repair it: nothing is written to the node.
Pushing the configuration from CABPT, and a Workflow-free install built on that, were discussed
on 2026-12-16 and set aside in favour of reporting first.

The operator who takes the first way out needs a configuration to apply. The one CABPT holds is
the Machine's bootstrap data secret, and today it can still carry the literal `PROVIDER_ID`
where the Machine's provider ID belongs. CABPT makes that secret right, so that it can be
applied as it is.

## Goals

- A Machine whose node is in maintenance mode shows `BootstrapConfigReady=False`, and with it
  `Ready=False`, with a reason and a message that name the state, the address and the way out.
- The maintenance check is a last resort. It runs only for a node that can be reached and whose
  authenticated Talos API does not work.
- The report clears by itself once the node is configured again.
- A Machine's bootstrap data secret carries the Machine's provider ID instead of the
  `PROVIDER_ID` placeholder as soon as the provider ID is known, with the same substitution the
  infrastructure provider makes when it first copies the secret.

## Non-goals

- Applying a configuration, installing, or writing META. Talos 1.14 gives a remote maintenance
  client the read-only role plus `ApplyConfiguration` and disk wipe; this change uses reads only.
- MachinePools. A pool's TalosConfig stands for many nodes and is skipped by the check, and its
  one shared secret keeps the placeholder: each member has a provider ID of its own, which
  CABPT already substitutes per member when it applies the configuration.
- Verifying that the thing answering at the Machine's address is that machine (no MAC or UUID
  check). The message names the address so the operator can tell.
- Wiring a MachineHealthCheck. One can already replace such a machine through its Node; the
  documentation says how.

## Anti-goals

- `Ready` changing for any TalosConfig whose node is not in maintenance mode. A machine that is
  still bootstrapping must report exactly what it reports today.
- Probing machines whose Node is Ready.
- Sending the machine configuration, or any other secret, to an unauthenticated endpoint.
- Changing what the infrastructure provider receives at first provisioning, or making an
  in-place update look pending or finished when it is not.

## Constraints

- Cluster API copies the TalosConfig's `Ready` condition onto the Machine as
  `BootstrapConfigReady` on every Machine reconcile, also after the data secret exists
  (`setBootstrapReadyCondition`, Cluster API v1.14.3). This is the channel to the Machine.
- `Ready` is today the summary of `DataSecretAvailable` alone, on purpose
  (`controllers/talosconfig_controller.go`, the deferred patch).
- In maintenance mode Talos serves its API with a self-signed certificate and without client
  authentication: `client.WithMaintenanceMode(addr, nil)` connects, `Version` answers, and the
  `runtime.MachineStatus` resource reports stage `maintenance`. A configured node demands a
  client certificate, so the same client is refused. The authenticated client built from the
  cluster's talosconfig fails against a node in maintenance mode (unknown certificate
  authority).
- With `talos.config=<url>` on the kernel command line, a node that cannot fetch its
  configuration retries and never enters maintenance mode. That state has no API and is out of
  reach of this check.
- The reconciler already opens authenticated node clients through `r.nodeClient` and the
  `NodeClientFactory` test seam (reset on delete, MachinePool in-place updates). Addresses come
  from `inplace.MachineAddresses`.
- The placeholder today: CABPT renders the secret before the Machine has a provider ID, so the
  secret carries `PROVIDER_ID`. Cluster API Provider Tinkerbell replaces it with the
  TinkerbellMachine's provider ID when it copies the secret into the Hardware's user data, on
  every reconcile, with a plain replace-all. CABPT replaces it with `Machine.spec.providerID`
  at the moment it applies a configuration itself (`inplace.WithProviderID`: the `UpdateMachine`
  hook and MachinePool members). The secret itself is never corrected. Both substitutions are a
  no-op on data that no longer carries the placeholder.
- Cluster API sets `Machine.spec.providerID` once the infrastructure reports provisioned, which
  is also when the Machine gets its addresses. Every Machine the check can reach therefore has
  a provider ID.
- Whether the secret matches the desired spec is decided by the hash annotation on it
  (`InPlaceConfigHashAnnotation`), never by its content.
- Built on `release/v0.12`, branch `feat/maintenance-mode-condition`.

## Approaches

1. **A TalosConfig condition that counts toward `Ready`** (chosen, 2026-12-16). Cluster API
   carries it to the Machine. No new permissions, and CABPT writes only its own object.
2. **A condition written straight onto the Machine.** Needs `machines/status` patch permission,
   and a custom Machine condition does not count toward the Machine's `Ready` without readiness
   gates on every Machine.
3. **Report from the in-place update hook only.** The hook already fails against such a node,
   but it runs only during an update, so a machine nobody is updating would never be reported.

For the provider ID (user requirement, 2026-12-16: replace it the way it is replaced at the
first copy; how is the author's call):

- **Correct the secret** (chosen). One artifact that is right for every later consumer, whatever
  the infrastructure provider.
- **Leave the secret, document a substitution** (a `sed`, or taking the Hardware's user data).
  No code, but the guarantee rests on the operator following the steps, and the second form is
  Tinkerbell-only.

## Design

### The condition

**Which TalosConfigs.** Owned by a Machine, data secret created, Machine not being deleted,
Machine has at least one address, and the Machine's `NodeReady` condition is not True (which
includes a Machine with no Node yet). Everything else: remove the condition, do not probe. The
check sits on the path a ready config takes through `Reconcile`, after the client config
reconcile. While a TalosConfig is eligible the reconcile is requeued after one minute; Machine
events (the Node turning Ready) arrive through the existing Machine watch.

**The check, in this order** (the order is the user's requirement):

1. Reach the node: a TCP connection to port 50000 on one of the addresses. Unreachable: stop,
   remove the condition.
2. Authenticated call: `Version` through the cluster's talosconfig. It works: the node is
   configured, remove the condition.
3. Last resort, maintenance probe: an unauthenticated client to the same address. `Version`
   answers, and `runtime.MachineStatus` reports stage `maintenance` when it can be read: set
   the condition. Anything else: remove the condition. CABPT does not guess.

Each step is bounded at 5 seconds.

**What it says.** Type `NodeConfigured`, status `False`, reason `MaintenanceMode`, message
along the lines of: `Talos at 10.1.40.32 is in maintenance mode: it has no machine
configuration. Apply Secret worker-abc-bootstrap-data (key "value") with talosctl apply-config
--insecure, or delete the Machine to re-provision it.` The condition is never set to True; it
exists only while the state is detected. It joins the `Ready` summary with
`IgnoreTypesIfMissing`, so its absence changes nothing, and it is added to the owned conditions
of the patch.

**Switch.** Manager flag `--enable-maintenance-mode-detection`, default true. Off: the
condition is removed and nothing is probed.

### The provider ID in the bootstrap data secret

For a TalosConfig owned by a Machine, whenever the Machine has a `spec.providerID` and the
secret's `value` carries the placeholder, CABPT replaces it there with `inplace.WithProviderID`.
Two places make that true at all times:

- when the secret is written or regenerated (`writeBootstrapData`), the data is substituted
  first if the Machine already has a provider ID, which covers every in-place update;
- on the path of a ready config, a secret that still carries the placeholder is corrected once
  the provider ID has appeared, which covers the first provisioning.

Until the Machine has a provider ID the secret keeps the placeholder, exactly as today, and the
infrastructure provider's own substitution at the first copy is untouched. The hash annotation
and the installer image annotation are not changed by the correction. This runs regardless of
the detection flag: it is a correction of the secret, not part of the check.

**Permissions.** None new for either part.

### Documentation

A README section: what the condition means; the way out as one command (the secret piped into
`talosctl apply-config --insecure`), with the note that the secret now carries the provider ID;
re-provisioning as the alternative; and the MachineHealthCheck that replaces such a machine
through its Node. `docs/in-place-updates.md` mentions the placeholder only for MachinePool
members, which stays true.

## Tests

- Unit, with the node client factory and the maintenance probe faked: each branch of the check
  order; the probe is not called when the authenticated call works or the node is unreachable.
- Reconciler tests (fake client, in the style of `controllers/reset_on_delete_test.go`),
  condition: it appears and `Ready` turns False for a Machine without a Ready Node
  whose probe reports maintenance; both clear when the probe stops reporting it and when the
  Node turns Ready; a bootstrapping TalosConfig and a MachinePool's TalosConfig are untouched;
  the flag turned off removes the condition.
- Reconciler tests, secret: the placeholder stays while the Machine has no provider ID; it is replaced
  once the provider ID is set; an in-place regeneration for a Machine that has a provider ID
  writes the secret already substituted, and the `UpdateMachine` hook still judges it fresh; a
  secret without the placeholder is not rewritten (no resourceVersion churn); a MachinePool's
  secret keeps the placeholder.

## Left to the builder

- Where the probe lives and the shape of its seam (next to `NodeClientFactory` in
  `internal/inplace`, or a package of its own).
- Exact message wording, and how the requeue fits the existing return paths of the ready-config
  branch.
- Whether the authenticated `Version` reuses `NodeClient` as is or needs a deadline of its own.
- Whether the correction on the ready path is its own small step or folded into the condition
  check's read of the Machine.

## After the review

Decided by the author while implementing and after the branch review, 2026-12-16. Not part of
what was approved above.

- A node that cannot be reached is asked about again after five minutes, not one. Finding a
  node unreachable is the expensive outcome, a connection attempt that runs into its 5 second
  bound per address, and many powered-off machines would otherwise keep the reconcile workers
  busy. Every other state is asked about again after one minute, as designed.
- The config's `Ready` condition takes the reason `MaintenanceMode` while the node is reported.
  Cluster API's summary copies the message of `NodeConfigured` but gives the generic reason
  `IssuesReported`, and the first goal wants a reason that names the state on the Machine.
- A Machine deleted with `spec.resetOnDelete` loses the condition as well; its deletion returns
  before the path the check sits on.
- A Machine in the middle of an in-place update is not checked: such a config does not take the
  ready path until Cluster API ends the update. What was reported before the update stays.
