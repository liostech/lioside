package ide

import "testing"

func TestZedIconsAndThemeParseCleanly(t *testing.T) {
	icons := []*struct {
		name string
		ok   bool
	}{
		{"folder", icFolder != nil},
		{"folderOpen", icFolderOpen != nil},
		{"file", icFile != nil},
		{"fileCode", icFileCode != nil},
		{"fileConfig", icFileConfig != nil},
		{"fileBraces", icFileBraces != nil},
		{"play", icPlay != nil},
		{"upload", icUpload != nil},
		{"terminal", icTerminal != nil},
		{"bug", icBug != nil},
		{"cpu", icCpu != nil},
		{"plug", icPlug != nil},
		{"sidebar", icSidebar != nil},
		{"panelBottom", icPanelBottom != nil},
	}
	for _, ic := range icons {
		if !ic.ok {
			t.Fatalf("icon %s failed to initialize", ic.name)
		}
	}
	th := NewZedTheme()
	if !th.Dark {
		t.Fatal("expected dark Zed theme")
	}
	et := NewEditorTheme(th)
	if et == nil {
		t.Fatal("expected non-nil editor theme")
	}
}
