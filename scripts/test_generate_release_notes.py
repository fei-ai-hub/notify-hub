import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().parent / "generate_release_notes.py"


def git(root: Path, *args: str) -> str:
    result = subprocess.run(
        ["git", "-c", "user.name=Test", "-c", "user.email=test@example.com", *args],
        cwd=root,
        capture_output=True,
        text=True,
        check=True,
    )
    return result.stdout.strip()


class GenerateReleaseNotesTest(unittest.TestCase):
    def test_lists_notify_hub_and_bot_bridge_images(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            git(root, "init", "-q")
            (root / "README.md").write_text("initial\n", encoding="utf-8")
            git(root, "add", "README.md")
            git(root, "commit", "-q", "-m", "chore: initial")
            git(root, "tag", "v0.1.0")
            (root / "README.md").write_text("next\n", encoding="utf-8")
            git(root, "add", "README.md")
            git(root, "commit", "-q", "-m", "feat: add qq bot")
            output = root / "notes.md"
            result = subprocess.run(
                [
                    sys.executable,
                    str(SCRIPT),
                    "--repo",
                    "fei-ai-hub/notify-hub",
                    "--version",
                    "v0.2.0",
                    "--commit",
                    "HEAD",
                    "--output",
                    str(output),
                ],
                cwd=root,
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(result.returncode, 0, result.stderr)
            notes = output.read_text(encoding="utf-8")
            self.assertTrue(notes.startswith("## notify-hub v0.2.0\n"))
            self.assertIn(
                "**镜像**：`ghcr.io/fei-ai-hub/notify-hub:v0.2.0`、"
                "`ghcr.io/fei-ai-hub/bot-bridge:v0.2.0`",
                notes,
            )
            self.assertIn(
                "**完整对比**：https://github.com/fei-ai-hub/notify-hub/compare/"
                "v0.1.0...v0.2.0",
                notes,
            )


if __name__ == "__main__":
    unittest.main()
