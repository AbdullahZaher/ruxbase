package core

// SetBackupBeforeCopy sets the backup test seam and returns a reset func.
func SetBackupBeforeCopy(fn func(name string)) func() {
	backupBeforeCopy = fn
	return func() { backupBeforeCopy = nil }
}
