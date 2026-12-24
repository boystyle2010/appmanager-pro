# Sealed secrets (Go)

The Go build encrypts reversible secrets in `appmanager.db` with AES-256-GCM. The key file is `/app/secret/key`, and that directory must be its own mount, outside `/DATA/AppData`. The default host path is `/DATA/appmanager-pro-secret`. The same disk is fine. The same directory as the database is not. If mount information cannot be read, the app does not create a key.

The key file starts with `v1` and then one line per key: a random 8-byte id and the key. A sealed cell is `v1:<keyid>:<ciphertext>` and is bound to its table, column and row, so cells cannot be swapped. `password_hash`, backup-code hashes and `api_tokens` (SHA-256) stay as they are. `secrets_sealed`, `secrets_phase` and `secrets_bak_stamp` stay plaintext.

On startup, leftover plaintext is sealed in one transaction, then the WAL is checkpointed and the database is vacuumed with secure delete. A crash in the transaction retries. A crash after the commit only scrubs. Configuration export (`.ampbak`) writes the decrypted values into the password-encrypted file. Restore seals them again with this machine's key before the transaction commits.

Losing the key file loses every sealed secret. The only recovery is a `.ampbak`. Browsers must subscribe again if the VAPID key was not in that backup. The in-app switch to the Python channel (`latest`) is blocked after sealing. Changing the image tag by hand is not supported: Python would send the sealed text as the secret. Switching back to a Go build that has this sealer still works, because the key is not inside the database.

`self-update-db.bak` taken before the sealing update is left in place until the helper has finished (success or rollback). It is then overwritten with zeros and removed only if its inode and size still match the stamp taken when scrubbing finished. A newer backup has a new inode and is never touched. If Docker cannot be asked whether the helper container is gone, or the stamp cannot be read, that pass does nothing. Overwriting with zeros and `VACUUM` do not erase old extents on a copy-on-write filesystem such as btrfs, including disk snapshots.
