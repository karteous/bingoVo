import importlib.util
import pathlib
import unittest

SCRIPT_PATH = pathlib.Path(__file__).resolve().parent / "next-version.py"
SPEC = importlib.util.spec_from_file_location("next_version", SCRIPT_PATH)
assert SPEC is not None and SPEC.loader is not None
next_version = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(next_version)


class NextVersionTest(unittest.TestCase):
    def test_empty_starts_at_zero(self) -> None:
        self.assertEqual(next_version.compute_next_version([]), "0.0.0")
        self.assertEqual(next_version.compute_next_version(["", "   "]), "0.0.0")

    def test_simple_increment(self) -> None:
        self.assertEqual(next_version.compute_next_version(["v0.0.0"]), "0.0.1")
        self.assertEqual(
            next_version.compute_next_version(["v0.0.0", "v0.0.5", "v0.0.2"]),
            "0.0.6",
        )

    def test_rollover_at_99(self) -> None:
        self.assertEqual(next_version.compute_next_version(["v0.0.99"]), "0.1.0")
        self.assertEqual(next_version.compute_next_version(["v0.1.99"]), "0.2.0")
        self.assertEqual(next_version.compute_next_version(["v0.99.99"]), "1.0.0")

    def test_ignores_prerelease_and_parses_ls_remote(self) -> None:
        lines = [
            "abc123\trefs/tags/v0.0.10",
            "def456\trefs/tags/v0.0.10^{}",
            "ghi789\trefs/tags/v9.9.9-rc1",
            "jkl000\trefs/tags/latest",
        ]
        self.assertEqual(next_version.compute_next_version(lines), "0.0.11")


if __name__ == "__main__":
    unittest.main()
