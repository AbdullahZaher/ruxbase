package core

// SetBackupBeforeCopy sets the backup test seam and returns a reset func.
func SetBackupBeforeCopy(fn func(name string)) func() {
	backupBeforeCopy = fn
	return func() { backupBeforeCopy = nil }
}

// LockRestore holds the restore lock of dataDir like a running restore does.
func LockRestore(dataDir string) (func(), error) {
	return lockRestore(dataDir)
}
