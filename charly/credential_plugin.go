package main

// credential_plugin.go is the CORE adapter for the externalized credential subsystem — the
// VNC-password read for check_endpoint_resolve.go's resolveVNCPassword (the ONE remaining
// in-core consumer). The store itself (keyring + config backends, `charly secrets`, the GPG
// `.secrets` surface) lives OUT-OF-PROCESS in candy/plugin-secrets; pluginCredentialStore
// forwards to verb:credential over the registry. What remains here is deliberately thin: no
// CredentialStore interface, no Get/Set/Delete/List/Name surface, no awaitUnlock and no
// Get-fallback (zero production callers — the keyring-unlock wait lives plugin-side in
// candy/plugin-pod's pluginAwaitKeyringUnlock).
const CredServiceVNC = "charly/vnc"
