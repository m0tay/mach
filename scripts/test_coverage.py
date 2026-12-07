import importlib.util
from pathlib import Path
import tempfile
import unittest


SPEC = importlib.util.spec_from_file_location("coverage_tool", Path(__file__).with_name("coverage.py"))
coverage_tool = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(coverage_tool)


class CoverageToolTest(unittest.TestCase):
    def profile(self, directory, name, lines):
        path = Path(directory) / name
        path.write_text("mode: set\n" + "\n".join(lines) + "\n")
        return path

    def test_exclusion_and_threshold_pass_fail(self):
        with tempfile.TemporaryDirectory() as temp:
            profile = self.profile(temp, "unit.out", [
                "github.com/x/pkg/a.go:1.1,1.2 2 1",
                "github.com/x/pkg/a.go:2.1,2.2 2 0",
                "github.com/x/internal/gen/generated.go:1.1,1.2 4 0",
            ])
            config = {"default": 50, "packages": {"github.com/x/pkg": 50}, "exclude": [{"glob": "internal/gen/**", "reason": "generated"}]}
            _, blocks = coverage_tool.read_profile(profile)
            filtered = coverage_tool.filtered_blocks(blocks, config["exclude"])
            rows = coverage_tool.package_stats(filtered, config)
            self.assertTrue(rows[0][-1])
            config["packages"]["github.com/x/pkg"] = 50
            self.assertTrue(coverage_tool.package_stats(filtered, config)[0][-1])
            config["packages"]["github.com/x/pkg"] = 50.1
            self.assertFalse(coverage_tool.package_stats(filtered, config)[0][-1])
            self.assertEqual(len(filtered), 2)

    def test_merge_uses_max_for_overlapping_blocks(self):
        with tempfile.TemporaryDirectory() as temp:
            first = self.profile(temp, "one.out", ["github.com/x/p.go:1.1,1.2 2 1"])
            second = self.profile(temp, "two.out", ["github.com/x/p.go:1.1,1.2 2 0", "github.com/x/p.go:2.1,2.2 1 1"])
            output = Path(temp) / "merged.out"
            coverage_tool.merge_profiles([first, second], output)
            _, blocks = coverage_tool.read_profile(output)
            self.assertEqual(blocks["github.com/x/p.go:1.1,1.2 2"], 1)
            self.assertEqual(blocks["github.com/x/p.go:2.1,2.2 1"], 1)

    def test_report_contains_table_and_top_files(self):
        config = {"default": 95, "packages": {}, "exclude": []}
        blocks = {
            "github.com/x/p.go:1.1,1.2 3": 0,
            "github.com/x/p.go:2.1,2.2 1": 1,
        }
        output, _ = coverage_tool.report(blocks, config)
        self.assertIn("Package", output)
        self.assertIn("FAIL", output)
        self.assertIn("github.com/x/p.go", output)


if __name__ == "__main__":
    unittest.main()
