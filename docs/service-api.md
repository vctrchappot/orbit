# Service API

Lets another system, such as a hosting panel or a deployment tool, run containers on your devices. It is for
machines; people use the dashboard. Orbit does not need it, knows no such system by name, and works the same when
it is off, which it is until an admin turns it on.

- **Contract:** [`contracts/service-api/v1.yaml`](../contracts/service-api/v1.yaml) (OpenAPI 3.1). It is the
  reference for every request, answer, error and event. This page explains how to use it.
- **Address:** `https://<your server>.ts.net/api/service/v1`, or `http://127.0.0.1:8080/api/service/v1` on the server.
- It uses the same devices, checks, backups and updates as the dashboard. See [Workloads](workloads.md).

## Setting it up

The device has to run workloads, with images of your own allowed ([how](workloads.md#setting-up-a-device)):

```bash
compute-hub-agent workloads setup --allow-own-images
```

Then in the dashboard, **Settings → Service API**, as an admin and with your password:

1. **Turn on** the API.
2. **New account** for each system: what it may do (scopes), on which devices, how much (quota) and from which
   addresses.
3. **New credential.** It is shown once and works for up to 365 days.

Anything the system wants to run appears on the same page and waits for your approval.

## Who may do what

A request passes only if all of this holds, in this order:

| Check | Otherwise |
| --- | --- |
| The credential (`Authorization: Bearer chv_…`) is valid, and the request has no `Origin` header | 401 `unauthorized` |
| No more than 600 requests a minute for the account | 429 `rate_limited` |
| The API is turned on | 403 `service_api_disabled` |
| The account is enabled, and the admin who last saved it still is an admin | 403 `account_disabled` |
| The caller's address is in one of the account's networks | 403 `network_denied` |
| The account has the scope of the endpoint | 403 `scope_denied` |
| The device was given to the account, and the workload, blueprint or login is its own | 404 `not_found` |
| No access rule takes the device away from the admin who vouches | 403 `access_denied` |

- **Networks** can only be loopback or addresses of the tailnet. The API opens no port of its own and is not
  reachable from the home network or the internet.
- **The admin who vouches** for an account limits it: [access rules](security.md#who-may-do-what) that take
  something away from them take it away from the account too.
- **Ownership:** an account sees only what it created. People see and manage everything, marked with the
  account's name.
- **Quota:** workloads, memory, CPU, processes, ports, data and backups. Stopped workloads count in full, and kept
  data counts as a workload. Too much data stops new deployments, starts and backups, not what runs.
- A credential works nowhere else, and browser sessions and API tokens do not work here. Terminal, files, power,
  security settings and people cannot be reached with it.

## Blueprints

A credential alone can never choose a program. The images and settings of a workload are a *blueprint*:

1. The service proposes it. Images need a digest, and it can say nothing that a
   [specification](workloads.md#specification) could not.
2. An admin approves it with their password. Root inside a container has to be allowed separately.
3. The service deploys it as often as its quota allows, filling in only the declared parameters and secrets.

A blueprint never changes. A new image is a new blueprint and a new approval. Taking an approval back stops new
deployments and updates; what runs goes on.

## Using it

```bash
API=https://orbit.example.ts.net/api/service/v1
AUTH="Authorization: Bearer $ORBIT_CREDENTIAL"

curl -H "$AUTH" $API/service                                   # version, scopes, quota
curl -H "$AUTH" $API/nodes                                     # devices and their features
curl -H "$AUTH" -H 'Content-Type: application/json' -d @blueprint.json $API/blueprints
curl -H "$AUTH" $API/blueprints/bp_…                           # until status is "approved"
curl -H "$AUTH" -H 'Content-Type: application/json' $API/workloads -d '{
  "reference": "customer-4711", "name": "Forum of customer 4711", "blueprint_id": "bp_…",
  "parameters": { "title": "Gardening" }, "secrets": { "dbpassword": "…" }, "backup_hour": 3 }'
curl -H "$AUTH" $API/workloads/wl_…                            # until state is "running"
```

The contract has a complete example of a blueprint. For a private image, save the login on the device first
(`PUT /nodes/{node}/registries/{host}`).

What a client has to get right:

- **Changes take time.** 202 means that the wish is saved. Read the workload until `state` fits; `pending` means
  that the device has not confirmed it, for example because it is off.
- **Repeat safely.** `reference` is your own name for a workload. Deploying the same one again returns the
  existing workload.
- **Two writers.** Send the `revision` you read as `If-Match`. If somebody, also a person in the dashboard, was
  faster, the answer is 412 `revision_mismatch`: read again, then decide.
- **After `node_error` or `node_timeout`** the change may have happened. Read before you repeat.
- **404 does not mean gone.** When a device is taken away from an account, its workloads there disappear from the
  API but go on running.
- **Do not keep a second truth.** Store the workload's id and your own data, and ask Orbit for the rest. `/events`
  says what changed, also what people did.
- **Ask what is possible** (`/service`, `features` of a node, `/placements`) instead of assuming it. Ignore unknown
  fields and accept unknown values of lists marked `x-extensible-enum`.

If the other system fails or its account is disabled, everything keeps running. If Orbit's server fails, that is
true as well: the device runs the containers by itself.

## Secrets

Secrets and registry passwords go to the device once. Core does not store or log them, and no endpoint returns
them. Credentials are stored as a hash.

## Revoking

| | Effect |
| --- | --- |
| Revoke a credential | At once. Others of the account go on. The service can also revoke its own (`DELETE /credential`) |
| Disable an account | No request passes. Its workloads keep running |
| Turn off the API | The same for all accounts |
| Delete an account | Its workloads become yours and keep running. Its registry logins stay on the devices until you remove them |

Every change is in the audit log with the account, the start of the credential and the `Orbit-Request-Id` of the
answer. Refused requests are noted too, repeated ones only up to a limit.

## Limits

- Opening a port beyond the tailnet is up to an admin in the dashboard. The API shows it (`reach`) and cannot
  change it. If a service switches to another program, the port closes again.
- A container on an Orbit device cannot call the API, because workloads can reach neither the tailnet nor the home
  network. The other system has to run elsewhere: on the server itself or another device of the tailnet.
- Orbit chooses a device once and never moves a workload by itself.
- There are no webhooks. Read `/events`.
- A health check runs as a program, without a shell. Devices with an older agent still need `/bin/sh` in the image.

## Versions

`info.version` follows semantic versioning. Within `/v1` changes only add. Anything else becomes `/v2`, served beside
`/v1` for at least 12 months.

Changing the contract:

1. Change `v1.yaml` and raise `info.version` and `ServiceAPIVersion` (`services/core/internal/api/service.go`).
2. `go test ./internal/api` compares it with `v1.lock.yaml`, the last published version, and fails on a breaking
   change. It also checks that routes, scopes, errors and events in the code are those of the contract, and that
   real requests and answers match the schemas.
3. With the release, copy `v1.yaml` to `v1.lock.yaml`.

## Testing

```bash
cd services/core && go test ./internal/api -run Service   # contract, lifecycle and security, without a device
make e2e-service                                          # a real device in a virtual machine, needs Lima
scripts/e2e-service/run.sh --serve                        # leaves an Orbit on http://127.0.0.1:8085 to build against
scripts/e2e-service/run.sh --delete                       # removes the virtual machine
```

[What was tried](workloads.md#service-api) for real, and what was not.
