//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// Exercise real NTFS writes between the writer's original observation and
// commit. A user edit/new file must survive; an error alone is insufficient.
func TestTeamFixedWriteConcurrentUserChanges(t *testing.T) {
	for _, existed := range []bool{true, false} {
		name := map[bool]string{true: "existing-file-edited", false: "absent-file-created"}[existed]
		t.Run(name, func(t *testing.T) {
			c := fixedWriteFixture(t)
			target := filepath.Join(c.Root, c.Arguments.Path)
			neighbor := filepath.Join(c.Root, "outside-grant.txt")
			if err := os.WriteFile(neighbor, []byte("unchanged neighbor\r\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if existed {
				if err := os.WriteFile(target, []byte("original\r\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			userBytes := []byte("user change: \u4e2d\u6587 \U0001f41f\r\n")
			observed := false
			_, err := nativeTeamFixedWrite(c, func() error {
				observed = true
				return os.WriteFile(target, userBytes, 0600)
			}, func() error { return nil })
			if !observed || err == nil {
				t.Fatalf("concurrent edit not rejected: observed=%v error=%v", observed, err)
			}
			actual, readErr := os.ReadFile(target)
			if readErr != nil || string(actual) != string(userBytes) {
				t.Fatalf("user bytes overwritten: %v", readErr)
			}
			actual, readErr = os.ReadFile(neighbor)
			if readErr != nil || string(actual) != "unchanged neighbor\r\n" {
				t.Fatalf("outside-grant file changed: %v", readErr)
			}
			if state := inspectNativeTeamFileCommitWithLimit(target, c.ProofDirectory, "write-"+c.OperationKey, teamFixedWriteLimit); state == "durably_applied" {
				t.Fatal("rejected concurrent change recorded as committed")
			}
		})
	}
}
