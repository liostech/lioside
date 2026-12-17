package ide

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFileManagerCRUD(t *testing.T) {
	dir := t.TempDir()
	app := NewApp()
	app.ProjectDir = dir
	app.ProjectName = filepath.Base(dir)

	// 1. Create folder
	app.PromptNewFolderIn("")
	app.NewFolderName = "src/drivers"
	app.CreateFolderFromModal()
	driversDir := filepath.Join(dir, "src", "drivers")
	if st, err := os.Stat(driversDir); err != nil || !st.IsDir() {
		t.Fatalf("expected folder %s to be created, err=%v", driversDir, err)
	}

	// 2. Create file inside folder
	app.PromptNewFileIn("src/drivers")
	if app.NewFileName != "src/drivers/" {
		t.Fatalf("expected prefilled prefix src/drivers/, got %q", app.NewFileName)
	}
	app.NewFileName += "sensor.h"
	app.CreateFileFromModal()
	sensorPath := filepath.Join(driversDir, "sensor.h")
	if _, err := os.Stat(sensorPath); err != nil {
		t.Fatalf("expected file %s to exist, err=%v", sensorPath, err)
	}
	if app.ActiveTab != sensorPath {
		t.Fatalf("expected newly created file to be opened in active tab, got %q", app.ActiveTab)
	}

	// 3. Path traversal must be blocked
	app.PromptNewFileIn("")
	app.NewFileName = "../escape.txt"
	app.CreateFileFromModal()
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "escape.txt")); !os.IsNotExist(err) {
		t.Fatalf("path traversal should have been blocked")
	}

	// 4. Rename open file and verify open tab updates
	app.PromptRename(sensorPath, false)
	app.RenameNewName = "src/drivers/imu.hpp"
	app.RenameFromModal()
	imuPath := filepath.Join(driversDir, "imu.hpp")
	if _, err := os.Stat(imuPath); err != nil {
		t.Fatalf("expected renamed file %s, err=%v", imuPath, err)
	}
	if app.ActiveTab != imuPath {
		t.Fatalf("expected active tab to track renamed file %s, got %s", imuPath, app.ActiveTab)
	}

	// 5. Rename parent folder and verify nested open tab updates
	app.PromptRename(driversDir, true)
	app.RenameNewName = "src/hal"
	app.RenameFromModal()
	movedImu := filepath.Join(dir, "src", "hal", "imu.hpp")
	if _, err := os.Stat(movedImu); err != nil {
		t.Fatalf("expected nested file after folder rename at %s, err=%v", movedImu, err)
	}
	if app.ActiveTab != movedImu {
		t.Fatalf("expected active tab to track folder rename %s, got %s", movedImu, app.ActiveTab)
	}

	// 6. Duplicate file
	app.DuplicateFile(movedImu)
	copyPath := filepath.Join(dir, "src", "hal", "imu_copy.hpp")
	if _, err := os.Stat(copyPath); err != nil {
		t.Fatalf("expected duplicated file %s, err=%v", copyPath, err)
	}
	if app.ActiveTab != copyPath {
		t.Fatalf("expected duplicated file to open, got %s", app.ActiveTab)
	}

	// 7. Delete file closes its tab
	app.PromptDelete(copyPath, false)
	app.ConfirmDelete()
	if _, err := os.Stat(copyPath); !os.IsNotExist(err) {
		t.Fatalf("expected deleted file to be removed")
	}
	for _, tab := range app.Tabs {
		if tab.Path == copyPath {
			t.Fatalf("expected deleted file tab to be closed")
		}
	}

	// 8. Delete folder closes nested tabs too
	halDir := filepath.Join(dir, "src", "hal")
	app.PromptDelete(halDir, true)
	app.ConfirmDelete()
	if _, err := os.Stat(halDir); !os.IsNotExist(err) {
		t.Fatalf("expected deleted folder to be removed")
	}
	if len(app.Tabs) != 0 {
		t.Fatalf("expected all nested tabs closed after folder delete, got %d", len(app.Tabs))
	}

	// 9. Deleting workspace root must be blocked
	app.PromptDelete(dir, true)
	app.ConfirmDelete()
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("workspace root must never be deleted")
	}
}
