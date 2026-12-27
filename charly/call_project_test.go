package main

import (
	"context"
	"errors"
	"os"
	"testing"
)

// theProject is the project of the calls a test records. A test that changes it puts it back.
var theProject = &callProject{}

func inTheProject(t *testing.T) context.Context { return withProject(t.Context(), theProject) }

// always are the same messages in every project.
func always(m *apiMessages) func(*callProject) *apiMessages {
	return func(*callProject) *apiMessages { return m }
}

// typedHere is the context of a command typed in this directory, whose project is not read.
func typedHere(t *testing.T) context.Context {
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return withProject(t.Context(), &callProject{dir: dir, unread: errors.New("the test does not read it")})
}

// at makes dir the directory of the test, and that of the command whose calls it records.
func at(t *testing.T, dir string) {
	t.Helper()
	t.Chdir(dir)
	here, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	was := theProject.dir
	theProject.dir = here
	t.Cleanup(func() { theProject.dir = was })
}
