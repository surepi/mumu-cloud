import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from mumu_agent.remote import AdbServerExited, RemoteAdb, remote_instances


class RemoteAdbTest(unittest.TestCase):
    def setUp(self):
        directory = self.enterContext(tempfile.TemporaryDirectory())
        self.settings = {
            "adb_path": "adb",
            "adb_state_dir": str(Path(directory)),
            "remote_host": "10.12.12.25",
            "remote_instances": [
                {"id": "win-3", "index": "3", "name": "HONOR Magic5 Pro", "port": 16480},
                {"id": "win-4", "index": "4", "name": "Samsung S24 Ultra", "port": 16512},
            ],
        }

    def test_explicit_endpoints_with_stable_identity(self):
        original = remote_instances(self.settings)
        self.assertEqual(original["win-3"].serial, "10.12.12.25:16480")
        self.settings["remote_instances"][0]["port"] = 16481
        updated = remote_instances(self.settings)
        self.assertEqual(original.keys(), updated.keys())
        self.assertEqual(updated["win-3"].serial, "10.12.12.25:16481")

    def test_refuses_ambiguous_ports(self):
        self.settings["remote_instances"][1]["port"] = 16480
        with self.assertRaisesRegex(ValueError, "重复"):
            remote_instances(self.settings)

    def test_discovery_only_connects_to_configured_endpoints_and_recovers(self):
        remote = RemoteAdb(self.settings)
        first = remote.instances["win-3"].serial
        second = remote.instances["win-4"].serial
        with patch.object(remote, "devices", side_effect=[
                {first: "device", second: "offline", "other-device": "device"},
                {first: "device", second: "offline", "other-device": "device"},
                {first: "device", second: "offline"},
                {first: "device", second: "device"},
        ]), patch.object(remote, "connect") as connect:
            with patch("mumu_agent.remote.time.monotonic", return_value=20):
                first_report = remote.discover()
                remote.discover()
            self.assertEqual(first_report["win-3"].state, "ready")
            self.assertEqual(first_report["win-4"].state, "unknown")
            self.assertEqual(set(first_report), {"win-3", "win-4"})
            connect.assert_called_once_with(remote.instances["win-4"])
            self.assertEqual(remote.discover()["win-4"].state, "ready")
            self.assertNotIn("win-4", remote.next_connect)

    def test_missing_isolated_server_cannot_fall_back_to_default_adb(self):
        remote = RemoteAdb(self.settings)
        with self.assertRaises(AdbServerExited), patch.object(remote, "run") as run:
            remote.discover()
        run.assert_not_called()


if __name__ == "__main__":
    unittest.main()
