// Package host measures the server the agent runs on.
package host

// Disk is a file system to measure. Path can be any file or directory on it; Name is what is shown.
type Disk struct{ Name, Path string }
