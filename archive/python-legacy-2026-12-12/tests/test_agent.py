import io
import json
import tempfile
import unittest
from concurrent.futures import Future
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path
from unittest.mock import Mock, patch

from PIL import Image

from mumu_agent.__main__ import Agent, AssignmentEnded, main
from mumu_agent.discovery import Instance, MuMu, parse_manager_output


def manager_rows(*rows):
    return json.dumps({str(row["index"]): row for row in rows}, ensure_ascii=False).encode("utf-8")


def manager_item(index, created, port=16384, name="模拟器"):
    return {
        "index": str(index), "created_timestamp": created,
        "is_process_started": True, "is_android_started": True,
        "adb_host_ip": "127.0.0.1", "adb_port": port, "name": name,
    }


class DiscoveryTest(unittest.TestCase):
    def test_instance_identity_and_port_changes(self):
        installation = "mumu-main"
        rows = [manager_item(n, n + 1, 16384 + n * 32) for n in range(7)]
        original = parse_manager_output(manager_rows(*rows), installation)
        self.assertEqual(len(original), 7)
        rows[0] = manager_item(0, 1, 16385, "改名")
        renamed = parse_manager_output(manager_rows(*rows), installation)
        self.assertEqual(set(original), set(renamed))
        first = next(iter(renamed.values()))
        self.assertEqual(first.serial, "127.0.0.1:16385")
        rows[0] = manager_item(0, 99, 16385)
        rebuilt = parse_manager_output(manager_rows(*rows), installation)
        self.assertEqual(len(set(renamed) - set(rebuilt)), 1)

    def test_unknown_missing_and_ambiguous_discovery(self):
        for raw in (b"null", b"broken", b'{"error_code":1}', b'{"index":"0"}'):
            with self.assertRaises(ValueError):
                parse_manager_output(raw, "test")
        ambiguous = parse_manager_output(manager_rows(manager_item(0, 1), manager_item(1, 2)), "test")
        self.assertEqual({instance.state for instance in ambiguous.values()}, {"unknown"})
        self.assertEqual({instance.serial for instance in ambiguous.values()}, {None})
        self.assertEqual(parse_manager_output(b"{}", "test"), {})


class LocalCheckTest(unittest.TestCase):
    def setUp(self):
        directory = self.enterContext(tempfile.TemporaryDirectory())
        self.config = Path(directory) / "agent.json"
        self.config.write_text(json.dumps({
            "adb_path": "adb.exe", "manager_path": "MuMuManager.exe", "installation_id": "fixture",
        }), encoding="utf-8")
        with io.BytesIO() as image:
            Image.new("RGB", (48, 80), "navy").save(image, format="PNG")
            self.png = image.getvalue()
        self.rows = (manager_item(0, 1, 16384), manager_item(3, 4, 16480))
        self.commands = self.enterContext(patch.object(MuMu, "run", side_effect=self.command))

    def command(self, executable, *args, timeout):
        if executable == "MuMuManager.exe" and args == ("info", "-v", "all"):
            return manager_rows(*self.rows)
        self.assertEqual(executable, "adb.exe")
        if args == ("devices",):
            return b"List of devices attached\n127.0.0.1:16480\tdevice\n"
        if args == ("-s", "127.0.0.1:16480", "get-state"):
            return b"device\n"
        if args == ("-s", "127.0.0.1:16480", "exec-out", "screencap", "-p"):
            return self.png
        self.fail(f"unexpected command: {args!r}")

    def run_check(self, *args):
        with patch("sys.argv", ["mumu_agent", "--config", str(self.config), "--check", "3", *args]), redirect_stdout(io.StringIO()) as output:
            main()
        return json.loads(output.getvalue())

    def test_captures_only_selected_instance_without_cloud_configuration(self):
        result = self.run_check()
        self.assertEqual((result["index"], result["serial"]), ("3", "127.0.0.1:16480"))
        self.assertEqual((result["width"], result["height"]), (48, 80))
        self.assertGreater(result["bytes"], 0)
        self.assertNotIn("output", result)
        self.assertEqual(sum("screencap" in call.args for call in self.commands.call_args_list), 1)

    def test_optional_jpeg_preserves_existing_file(self):
        destination = self.config.with_name("mumu-3.jpg")
        result = self.run_check("--output", str(destination))
        self.assertEqual(Path(result["output"]), destination)
        with Image.open(destination) as image:
            self.assertEqual((image.format, image.size), ("JPEG", (48, 80)))
        previous = destination.read_bytes()
        with redirect_stderr(io.StringIO()) as error, self.assertRaises(SystemExit) as exit_code:
            self.run_check("--output", str(destination))
        self.assertEqual(exit_code.exception.code, 1)
        self.assertIn("截图文件已存在", error.getvalue())
        self.assertEqual(destination.read_bytes(), previous)

    def test_rejects_ambiguous_mapping_before_capture(self):
        self.rows = (manager_item(0, 1, 16480), manager_item(3, 4, 16480))
        with redirect_stderr(io.StringIO()) as error, self.assertRaises(SystemExit) as exit_code:
            self.run_check()
        self.assertEqual(exit_code.exception.code, 1)
        self.assertIn("ADB 映射不明确", error.getvalue())
        self.assertEqual(self.commands.call_count, 1)

    def test_reports_invalid_screenshot(self):
        self.png = b"invalid screenshot"
        with redirect_stderr(io.StringIO()) as error, self.assertRaises(SystemExit) as exit_code:
            self.run_check()
        self.assertEqual(exit_code.exception.code, 1)
        self.assertIn("无法解码的 PNG", error.getvalue())


class AgentScheduleTest(unittest.TestCase):
    def test_bounded_demand_work_and_stale_upload(self):
        mumu, transport, workers = Mock(), Mock(), Mock()
        agent = Agent(mumu, transport, 1)
        instances = {str(i): Instance(str(i), str(i), str(i), "ready", f"emulator-{5560 + i}") for i in range(7)}
        mumu.discover.return_value = instances
        transport.sync.return_value = []
        workers.submit.side_effect = lambda *_args: Future()
        active = {}
        with patch("mumu_agent.__main__.time.monotonic", return_value=50):
            agent.sync()
            agent.schedule(workers, active, 50)
        workers.submit.assert_not_called()
        transport.sync.return_value = [{"local_id": key, "id": key, "ttl_ms": 8000} for key in instances]
        with patch("mumu_agent.__main__.time.monotonic", return_value=55):
            agent.sync()
            agent.schedule(workers, active, 55)
            agent.schedule(workers, active, 55)
        self.assertEqual(list(active), ["0"])
        self.assertEqual(workers.submit.call_count, 1)
        mumu.screenshot.return_value = b"fake-image"
        with patch("mumu_agent.__main__.time.monotonic", return_value=62.9):
            agent.capture(instances["0"], "0", 1)
        transport.upload.assert_called_once_with("0", "0", 1, b"fake-image")
        with patch("mumu_agent.__main__.time.monotonic", return_value=63):
            with self.assertRaises(AssignmentEnded):
                agent.capture(instances["0"], "0", 2)
        self.assertEqual(transport.upload.call_count, 1)


if __name__ == "__main__":
    unittest.main()
