package main

// setActiveProjectDigest makes digest the project of the calls core sends from here on.
func setActiveProjectDigest(digest string) {
	hostAuthMu.Lock()
	defer hostAuthMu.Unlock()
	activeProjectDigest = digest
}

// currentProjectDigest is the digest of the loaded project (D-LOAD-4), empty while none is loaded.
func currentProjectDigest() string {
	hostAuthMu.RLock()
	defer hostAuthMu.RUnlock()
	return activeProjectDigest
}
