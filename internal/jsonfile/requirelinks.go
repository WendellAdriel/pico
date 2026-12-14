package jsonfile

import (
	"errors"
	"os"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// Requirement is a package name and the constraint require writes for it.
type Requirement struct{ Name, Constraint string }

// RequireLinks is RequireCommand::updateFile: each requirement goes into requireKey and leaves removeKey.
// The manipulator keeps the file's formatting; when it cannot, the file is decoded and written again.
func RequireLinks(file *File, requirements []Requirement, requireKey, removeKey string, sortPackages bool) error {
	contents, err := os.ReadFile(file.Path)
	if err != nil {
		return err
	}
	if edited, ok, err := requireLinksCleanly(string(contents), requirements, requireKey, removeKey, sortPackages); err != nil {
		return err
	} else if ok {
		return fsutil.SafeFilePutContents(file.Path, []byte(edited), 0o644)
	}

	data, err := file.Read()
	if err != nil {
		return err
	}
	root, ok := data.(*phpjson.Array)
	if !ok {
		return errors.New("Cannot use a scalar value as an array")
	}
	for _, req := range requirements {
		links, err := childArray(root, requireKey)
		if err != nil {
			return err
		}
		links.SetString(req.Name, req.Constraint)
		if removed, ok := root.GetString(removeKey); ok {
			if removed, ok := removed.(*phpjson.Array); ok && removed.Has(req.Name) {
				removed.DeleteString(req.Name)
				if removed.Len() == 0 {
					root.DeleteString(removeKey)
				}
			}
		}
	}
	restoreEmptyObjects(root)
	return file.Write(root)
}

func requireLinksCleanly(contents string, requirements []Requirement, requireKey, removeKey string, sortPackages bool) (string, bool, error) {
	m, err := NewManipulator(contents)
	if err != nil {
		return "", false, err
	}
	ok, err := m.Apply(func(m *Manipulator) (bool, error) {
		for _, req := range requirements {
			if ok, err := m.AddLink(requireKey, req.Name, req.Constraint, sortPackages); err != nil || !ok {
				return false, err
			}
			if ok, err := m.RemoveLink(removeKey, req.Name); err != nil || !ok {
				return false, err
			}
		}
		return true, nil
	})
	if err != nil || !ok {
		return "", false, err
	}
	return m.Contents(), true, nil
}
