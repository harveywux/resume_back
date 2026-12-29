# HiHired VM deployments

PRs to `main` run the tests and build without cloud access. Pushes to `main` also publish the tested archive. See [backend deployments](https://github.com/harveywux/resume_back/actions/workflows/deploy-backend.yml). **Run workflow → main** retries the latest version; revert a commit on `main` to undo a successful release.

The backend archive contains only the Linux amd64 executable and its two Python scripts. The VM switches the application directory, restarts `hihired.service` as its configured unprivileged user, and checks the loopback health endpoint. The frontend workflow only switches static files. A shared host lock serializes activation. Failed health checks restore the prior release. A later public HTTPS check also detects ingress issues, but does not itself switch releases.

## Operator notes

If GitHub misses a push, `check-deployment.yml` checks the tip of main every 20 minutes and dispatches the normal workflow only if that commit has no run. Scheduling is best effort. A failed, cancelled or explicitly skipped commit is not retried automatically.

- Keep the PostgreSQL database, private resumes, environment files, Python environment and browser runtime outside release directories. Plan schema changes and new system dependencies separately, before deploying incompatible code. Never reinitialize production on push.
- The Workload Identity provider accepts only the two repository IDs, named production workflows, production environment and main ref. Each repository impersonates its own non-admin OS Login account. IAP restricts the connection to SSH on the VM. The VM pins each account to its own command via `ForceCommand` and an exact sudoers rule. Do not add project-wide SSH metadata permissions.
- After replacing a VM, verify its SSH host key from the cloud console before changing the pinned public host key. Keep IAM conditions, the public IP, TLS configuration and both workflows in sync. Changing workflow paths requires updating the provider condition.
- The application pipelines cannot update this root-owned helper. For an operator-reviewed change, run `python3 -B -m unittest discover -s ops/gcp -p test_release.py` on Linux and install the reviewed file with `sudo install -o root -g root -m 0755 ops/gcp/release.py /usr/local/sbin/hihired-release`.
- On failure, inspect the Actions log, `systemctl status hihired nginx` and `journalctl -u hihired`. If rollback itself reports a failure, inspect the saved recovery record and service state before retrying. Leave the managed release directories intact.
