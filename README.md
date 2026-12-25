# slotpoll

Validator operators choose the time slots at which they can attend a gno.land chain upgrade. The poll shows which slots gather enough voting power.

## Try it

```sh
make run
```

Open <http://127.0.0.1:8080/admin>, create a poll and open its link. Data goes to `slotpoll.db` in the current folder. `make` lists the other targets.

## How voting power counts

- A validator counts for a slot when at least one of its operators answered Yes. Its voting power counts once.
- A slot has enough when `3 * yes > 2 * total`, in integers. Exactly 2/3 is not enough.
- `total` is the whole valset, including validators nobody answered for.

Mainnet and Onyx valsets are read from gnockpit when a poll is created, then only when an admin checks for changes and confirms them.

## Settings

| Flag | Default | Meaning |
| --- | --- | --- |
| `--base-url` | required | Public address, used in links |
| `--listen` | `127.0.0.1:8080` | Address to listen on |
| `--db` | `slotpoll.db` | Database file |
| `--mainnet-url` | gnockpit of Mainnet | Status address to read the valset from |
| `--onyx-url` | gnockpit of Onyx | Same for Onyx |
| `--alb-region`, `--alb-arn`, `--alb-client-id`, `--alb-issuer` | | The load balancer and Cognito client that sign admins in |
| `--local-admin` | | Email of an admin signed in without any check. Only accepted on a loopback address |

Either all four `--alb-*` flags or `--local-admin` are required.

## Behind the load balancer

- Require sign-in on `/admin` and `/admin/*`. Forward everything else without it.
- The app checks the signature, load balancer, client, issuer and expiry of the `x-amzn-oidc-data` header. It has no allow list of its own: whoever Cognito lets in is an admin.
- The app must only be reachable through the load balancer. It limits password tries by the last `X-Forwarded-For` address, which the load balancer writes.
- Health check: `/healthz`.

## Container

`make image` builds `slotpoll:dev`. It listens on port 8080, runs as user 10001, works with a read-only root file system and writes only to `/data`.

## Backup

The database is SQLite in WAL mode: `slotpoll.db` with its `-wal` file. A disk snapshot holds both and is safe to restore. To copy it from a running server, use `sqlite3 slotpoll.db ".backup copy.db"`, not `cp`.

## Font

Hanken Grotesk, under the SIL Open Font License (`internal/web/static/OFL.txt`).
