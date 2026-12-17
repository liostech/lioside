package pio

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/liostech/lioside/pkg/ext"
)

// TestCaseStatus indicates the outcome of a single embedded unit test case.
type TestCaseStatus string

const (
	TestPassed  TestCaseStatus = "PASSED"
	TestFailed  TestCaseStatus = "FAILED"
	TestIgnored TestCaseStatus = "IGNORED"
)

// TestCase represents one parsed test case from `pio test` output.
type TestCase struct {
	Suite   string
	Name    string
	File    string
	Line    int // 0-based line number (when available)
	Status  TestCaseStatus
	Message string
}

// TestSummary summarizes a PlatformIO test run.
type TestSummary struct {
	Cases   []TestCase
	Passed  int
	Failed  int
	Ignored int
}

var (
	// Matches PlatformIO 6 Unity/GoogleTest output lines:
	// test/test_basic/test_main.cpp:15:test_led_pin    [PASSED]
	// test/test_basic/test_main.cpp:22:test_math       [FAILED]
	pioTestCaseRe = regexp.MustCompile(`^([^\s:]+):(\d+):([^\s\[]+)\s+\[(PASSED|FAILED|IGNORED)\]`)

	// Matches alternative Unity format:
	// test_basic/test_main.cpp:18:test_math:PASS
	// test_basic/test_main.cpp:24:test_math:FAIL: Expected 4 Was 5
	unityColonRe = regexp.MustCompile(`^([^\s:]+):(\d+):([^:\s]+):(PASS|FAIL|IGNORE)(?::\s*(.*))?$`)

	// Matches PlatformIO 6 inline failure detail:
	// test/test_basic/test_main.cpp:22: Expected 4 Was 5
	unityFailMsgRe = regexp.MustCompile(`^([^\s:]+):(\d+):\s+(.+)$`)
)

// DiscoverTestSuites scans <projectDir>/test for runnable PlatformIO test suite directories or files.
func DiscoverTestSuites(projectDir string) []string {
	if projectDir == "" {
		return nil
	}
	testRoot := filepath.Join(projectDir, "test")
	entries, err := os.ReadDir(testRoot)
	if err != nil {
		return nil
	}
	var suites []string
	hasRootFiles := false
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || strings.EqualFold(name, "README") {
			continue
		}
		if e.IsDir() {
			suites = append(suites, name)
		} else if isTestSourceFile(name) {
			hasRootFiles = true
		}
	}
	if hasRootFiles && len(suites) == 0 {
		suites = append(suites, "*")
	}
	slices.Sort(suites)
	return suites
}

func isTestSourceFile(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".c" || ext == ".cpp" || ext == ".cc" || ext == ".cxx" || ext == ".ino"
}

// ParseTestOutput extracts structured TestCases and failure diagnostics from `pio test` logs.
func ParseTestOutput(projectDir, output string) (TestSummary, []ext.Diagnostic) {
	var summary TestSummary
	var diags []ext.Diagnostic
	var lastMsgByFileLine = map[string]string{}

	lines := strings.Split(output, "\n")
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}

		if m := pioTestCaseRe.FindStringSubmatch(line); m != nil {
			file := resolveTestFile(projectDir, m[1])
			ln := parseLine0(m[2])
			st := TestCaseStatus(m[4])
			tc := TestCase{
				Suite:  suiteFromPath(m[1]),
				Name:   strings.TrimSpace(m[3]),
				File:   file,
				Line:   ln,
				Status: st,
			}
			if msg := lastMsgByFileLine[fmt.Sprintf("%s:%d", m[1], ln)]; msg != "" {
				tc.Message = msg
			}
			appendTestCase(&summary, &diags, tc)
			continue
		}

		if m := unityColonRe.FindStringSubmatch(line); m != nil {
			file := resolveTestFile(projectDir, m[1])
			ln := parseLine0(m[2])
			st := TestPassed
			switch m[4] {
			case "FAIL":
				st = TestFailed
			case "IGNORE":
				st = TestIgnored
			}
			tc := TestCase{
				Suite:   suiteFromPath(m[1]),
				Name:    strings.TrimSpace(m[3]),
				File:    file,
				Line:    ln,
				Status:  st,
				Message: strings.TrimSpace(m[5]),
			}
			appendTestCase(&summary, &diags, tc)
			continue
		}

		// Capture assertion message line that precedes or follows a [FAILED] case
		if m := unityFailMsgRe.FindStringSubmatch(line); m != nil && !strings.Contains(line, "warning:") && !strings.Contains(line, "error:") {
			ln := parseLine0(m[2])
			key := fmt.Sprintf("%s:%d", m[1], ln)
			msg := strings.TrimSpace(m[3])
			lastMsgByFileLine[key] = msg
			// Attach to matching failed case if already recorded
			file := resolveTestFile(projectDir, m[1])
			for i := range summary.Cases {
				if summary.Cases[i].File == file && summary.Cases[i].Line == ln && summary.Cases[i].Status == TestFailed && summary.Cases[i].Message == "" {
					summary.Cases[i].Message = msg
				}
			}
		}
	}
	return summary, diags
}

func appendTestCase(summary *TestSummary, diags *[]ext.Diagnostic, tc TestCase) {
	summary.Cases = append(summary.Cases, tc)
	switch tc.Status {
	case TestPassed:
		summary.Passed++
	case TestFailed:
		summary.Failed++
		msg := "Test failed: " + tc.Name
		if tc.Message != "" {
			msg += " — " + tc.Message
		}
		*diags = append(*diags, ext.Diagnostic{
			File:     tc.File,
			Line:     tc.Line,
			Col:      0,
			EndLine:  tc.Line,
			EndCol:   80,
			Severity: ext.SeverityError,
			Source:   "pio-test",
			Message:  msg,
		})
	case TestIgnored:
		summary.Ignored++
	}
}

func resolveTestFile(projectDir, raw string) string {
	if filepath.IsAbs(raw) || projectDir == "" {
		return filepath.Clean(raw)
	}
	return filepath.Clean(filepath.Join(projectDir, raw))
}

func suiteFromPath(raw string) string {
	slash := filepath.ToSlash(raw)
	parts := strings.Split(slash, "/")
	if len(parts) >= 3 && parts[0] == "test" {
		return parts[1]
	}
	if len(parts) >= 2 {
		return parts[0]
	}
	return "default"
}

func parseLine0(s string) int {
	n := 0
	for _, r := range s {
		if r >= '0' && r <= '9' {
			n = n*10 + int(r-'0')
		}
	}
	if n > 0 {
		return n - 1
	}
	return 0
}

// CreateStarterTest creates a clean PlatformIO Unity starter test under test/test_basic/test_main.cpp.
func CreateStarterTest(projectDir, framework string) (string, error) {
	if projectDir == "" {
		return "", fmt.Errorf("no project open")
	}
	suiteDir := filepath.Join(projectDir, "test", "test_basic")
	if err := os.MkdirAll(suiteDir, 0o755); err != nil {
		return "", err
	}
	target := filepath.Join(suiteDir, "test_main.cpp")
	if _, err := os.Stat(target); err == nil {
		return target, nil
	}

	var src string
	if framework == "espidf" || framework == "native" {
		src = `#include <unity.h>

void setUp(void) {}
void tearDown(void) {}

void test_sanity_math(void) {
    TEST_ASSERT_EQUAL(4, 2 + 2);
}

int main(int argc, char **argv) {
    (void)argc;
    (void)argv;
    UNITY_BEGIN();
    RUN_TEST(test_sanity_math);
    return UNITY_END();
}
`
	} else {
		src = `#include <Arduino.h>
#include <unity.h>

void setUp(void) {}
void tearDown(void) {}

void test_led_pin_defined(void) {
#ifdef LED_BUILTIN
    TEST_ASSERT_GREATER_OR_EQUAL(0, LED_BUILTIN);
#else
    TEST_PASS_MESSAGE("No LED_BUILTIN macro on this board");
#endif
}

void test_sanity_math(void) {
    TEST_ASSERT_EQUAL(4, 2 + 2);
}

void setup() {
    delay(2000); // Wait for serial monitor / test transport
    UNITY_BEGIN();
    RUN_TEST(test_led_pin_defined);
    RUN_TEST(test_sanity_math);
    UNITY_END();
}

void loop() {}
`
	}
	if err := os.WriteFile(target, []byte(src), 0o644); err != nil {
		return "", err
	}
	return target, nil
}
