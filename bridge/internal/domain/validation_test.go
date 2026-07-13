package domain

import "testing"

func TestValidateRelativePathRejectsSensitiveAndNonCanonicalPaths(t *testing.T) {
	valid := []string{"README.md", "bridge/internal/domain/validation.go", "docs/.visible-note"}
	for _, path := range valid {
		if err := ValidateRelativePath("path", path); err != nil {
			t.Errorf("ValidateRelativePath(%q): %v", path, err)
		}
	}

	invalid := []string{
		"/etc/passwd",
		"../outside",
		"bridge/./main.go",
		"bridge//main.go",
		".git/config",
		".env",
		"config/.env.production",
		".npmrc",
		"node_modules/pkg/index.js",
		"dist/app.js",
		"build/output",
		"vendor/module/file.go",
		".ssh/id_ed25519",
		`bridge\main.go`,
	}
	for _, path := range invalid {
		if err := ValidateRelativePath("path", path); err == nil {
			t.Errorf("ValidateRelativePath(%q) unexpectedly succeeded", path)
		}
	}
}

func TestValidateAbsolutePathRequiresLexicallyCanonicalPath(t *testing.T) {
	for _, path := range []string{"/tmp/derby-fixture/project", `C:\derby\fixture\project`} {
		if err := ValidateAbsolutePath("root_path", path); err != nil {
			t.Errorf("ValidateAbsolutePath(%q): %v", path, err)
		}
	}
	for _, path := range []string{"relative/project", "/tmp/project/../escape", "/tmp/project/./source", "/tmp/project/", "/tmp//project"} {
		if err := ValidateAbsolutePath("root_path", path); err == nil {
			t.Errorf("ValidateAbsolutePath(%q) unexpectedly succeeded", path)
		}
	}
}
