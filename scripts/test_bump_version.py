import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

SCRIPTS_DIR = Path(__file__).resolve().parent
BUMP_SCRIPT = SCRIPTS_DIR / "bump_version.py"
CHECK_SCRIPT = SCRIPTS_DIR / "check_release_version.py"


def make_fixture(root: Path, current: str = "v0.9.1") -> None:
    (root / "scripts").mkdir(parents=True)
    shutil.copy2(CHECK_SCRIPT, root / "scripts" / "check_release_version.py")
    (root / "docs").mkdir()
    (root / "README.md").write_text(
        "\n".join(
            [
                "# notify-hub",
                f"当前版本：`{current}`。测试用版本声明",
                f"镜像在 `compose.yaml` 中固定为 `ghcr.io/fei-ai-hub/notify-hub:{current}`，不要使用 latest。",
                f"| 应用镜像 | ghcr.io/fei-ai-hub/notify-hub:{current} |",
                f"- `{current}`：历史版本记录",
                "",
            ]
        ),
        encoding="utf-8",
    )
    (root / "AGENTS.md").write_text(
        f"- 版本：`{current}`。版本号由 Makefile 注入。\n"
        f"- 历史版本 `{current}` 记录保持不变。\n",
        encoding="utf-8",
    )
    (root / "Dockerfile").write_text(
        f"FROM scratch\nARG VERSION={current}\n", encoding="utf-8"
    )
    (root / "Makefile").write_text(
        f"APP := notify-hub\nVERSION ?= {current}\n", encoding="utf-8"
    )
    (root / "compose.yaml").write_text(
        f"services:\n  notify-hub:\n    image: ghcr.io/fei-ai-hub/notify-hub:{current}\n",
        encoding="utf-8",
    )
    (root / "compose.dev.yaml").write_text(
        f"services:\n  notify-hub:\n    image: notify-hub:{current}\n"
        f"    build:\n      args:\n        VERSION: \"{current}\"\n",
        encoding="utf-8",
    )
    (root / "compose.e2e.yaml").write_text(
        f"services:\n  notify-hub:\n    build:\n      args:\n        VERSION: \"{current}\"\n",
        encoding="utf-8",
    )
    (root / "docs" / "operations.md").write_text(
        "\n".join(
            [
                "# notify-hub 部署与运维",
                "",
                "```yaml",
                f"image: ghcr.io/fei-ai-hub/notify-hub:{current}",
                "```",
                "",
                f"历史版本 {current} 的说明保持不变。",
                "",
            ]
        ),
        encoding="utf-8",
    )


def run_bump(root: Path, version: str):
    return subprocess.run(
        [
            sys.executable,
            str(BUMP_SCRIPT),
            "--version",
            version,
            "--root",
            str(root),
        ],
        capture_output=True,
        text=True,
        check=False,
    )


class BumpVersionTest(unittest.TestCase):
    def test_bump_updates_all_declarations_and_preserves_history(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            make_fixture(root)
            result = run_bump(root, "v0.10.0")
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertIn("updated version v0.9.1 -> v0.10.0", result.stdout)
            for relative_path in (
                "README.md",
                "AGENTS.md",
                "Dockerfile",
                "Makefile",
                "compose.yaml",
                "compose.dev.yaml",
                "compose.e2e.yaml",
                "docs/operations.md",
            ):
                self.assertIn(relative_path, result.stdout)

            readme = (root / "README.md").read_text(encoding="utf-8")
            self.assertIn("当前版本：`v0.10.0`", readme)
            self.assertIn("ghcr.io/fei-ai-hub/notify-hub:v0.10.0", readme)
            self.assertIn("| 应用镜像 | ghcr.io/fei-ai-hub/notify-hub:v0.10.0 |", readme)
            self.assertIn("- `v0.9.1`：历史版本记录", readme)
            self.assertNotIn("v0.10.0`：历史版本记录", readme)

            agents = (root / "AGENTS.md").read_text(encoding="utf-8")
            self.assertIn("- 版本：`v0.10.0`。", agents)
            self.assertIn("- 历史版本 `v0.9.1` 记录保持不变。", agents)

            self.assertIn("ARG VERSION=v0.10.0", (root / "Dockerfile").read_text())
            self.assertIn("VERSION ?= v0.10.0", (root / "Makefile").read_text())
            self.assertIn(
                "image: ghcr.io/fei-ai-hub/notify-hub:v0.10.0",
                (root / "compose.yaml").read_text(),
            )
            compose_dev = (root / "compose.dev.yaml").read_text()
            self.assertIn("image: notify-hub:v0.10.0", compose_dev)
            self.assertIn('VERSION: "v0.10.0"', compose_dev)
            self.assertIn(
                'VERSION: "v0.10.0"', (root / "compose.e2e.yaml").read_text()
            )

            operations = (root / "docs" / "operations.md").read_text(encoding="utf-8")
            self.assertIn("image: ghcr.io/fei-ai-hub/notify-hub:v0.10.0", operations)
            self.assertIn("历史版本 v0.9.1 的说明保持不变。", operations)

    def test_rejects_invalid_versions_and_preserves_files(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            make_fixture(root)
            before = {
                path: path.read_text(encoding="utf-8")
                for path in root.rglob("*")
                if path.is_file()
            }
            for version in (
                "0.10.0",
                "v0.10",
                "v0.10.0-rc.1",
                "v0.10.0.1",
                "v0.10.0 ",
                "",
            ):
                with self.subTest(version=version):
                    result = run_bump(root, version)
                    self.assertEqual(result.returncode, 1)
                    self.assertIn("bump version failed", result.stderr)
            after = {
                path: path.read_text(encoding="utf-8")
                for path in root.rglob("*")
                if path.is_file()
            }
            self.assertEqual(after, before)

    def test_rejects_equal_and_downgrade_versions(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            make_fixture(root)
            original_makefile = (root / "Makefile").read_text(encoding="utf-8")
            for version in ("v0.9.1", "v0.9.0", "v0.0.1"):
                with self.subTest(version=version):
                    result = run_bump(root, version)
                    self.assertEqual(result.returncode, 1)
                    self.assertIn("must be greater than current version", result.stderr)
                    self.assertEqual(
                        (root / "Makefile").read_text(encoding="utf-8"),
                        original_makefile,
                    )

    def test_missing_or_duplicate_declaration_fails_without_writing(self):
        for name, mutate in (
            (
                "missing",
                lambda root: (root / "README.md").write_text(
                    "# notify-hub\n", encoding="utf-8"
                ),
            ),
            (
                "duplicate",
                lambda root: (root / "Dockerfile").write_text(
                    "ARG VERSION=v0.9.1\nARG VERSION=v0.9.1\n", encoding="utf-8"
                ),
            ),
            (
                "missing current version",
                lambda root: (root / "Makefile").write_text(
                    "APP := notify-hub\n", encoding="utf-8"
                ),
            ),
            (
                "missing operations image",
                lambda root: (root / "docs" / "operations.md").write_text(
                    "# notify-hub 部署与运维\n", encoding="utf-8"
                ),
            ),
        ):
            with self.subTest(name=name):
                with tempfile.TemporaryDirectory() as tmp:
                    root = Path(tmp)
                    make_fixture(root)
                    mutate(root)
                    before = {
                        path: path.read_text(encoding="utf-8")
                        for path in root.rglob("*")
                        if path.is_file()
                    }
                    result = run_bump(root, "v0.10.0")
                    self.assertEqual(result.returncode, 1)
                    self.assertIn("bump version failed", result.stderr)
                    after = {
                        path: path.read_text(encoding="utf-8")
                        for path in root.rglob("*")
                        if path.is_file()
                    }
                    self.assertEqual(after, before)


if __name__ == "__main__":
    unittest.main()
