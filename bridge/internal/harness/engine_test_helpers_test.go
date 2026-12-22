package harness

import "os"

func osMkdirAll(path string) error               { return os.MkdirAll(path, 0o700) }
func osWriteFile(path string, data []byte) error { return os.WriteFile(path, data, 0o600) }
