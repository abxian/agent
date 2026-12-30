//go:build !unix

package main

func defaultExitAfterUpdate() {
	prepareForUpdateRestart()
	exitUpdatedProcess(1)
}
