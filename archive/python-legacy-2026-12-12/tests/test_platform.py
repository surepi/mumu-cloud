import io
import tempfile
import unittest
from contextlib import AsyncExitStack
from pathlib import Path
from unittest.mock import patch
from uuid import uuid4

import httpx
from PIL import Image

from mumu_cloud.app import PASSWORDS, create_app
from mumu_cloud.store import Store

PASSWORD = "test-only-password"
BASE_URL = "https://mumu.test"


class PlatformTest(unittest.IsolatedAsyncioTestCase):
    async def asyncSetUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        path = Path(directory.name) / "test.sqlite3"
        self.clock = 500.0
        self.enterContext(patch("mumu_cloud.app.monotonic", side_effect=lambda: self.clock))
        self.app = create_app(path)
        self.store = Store(path)
        self.stack = AsyncExitStack()
        self.addAsyncCleanup(self.stack.aclose)
        await self.stack.enter_async_context(self.app.router.lifespan_context(self.app))
        with self.store.transaction() as db:
            db.execute("INSERT INTO users VALUES (?, 'admin', ?, 'admin', 1)", (uuid4().hex, PASSWORDS.hash(PASSWORD)))
        self.admin = await self.client()
        await self.login(self.admin, "admin")
        self.agent = await self.client()
        self.host = await self.new_host("试点一号")
        self.run_id = uuid4().hex

    async def client(self):
        return await self.stack.enter_async_context(httpx.AsyncClient(
            transport=httpx.ASGITransport(app=self.app), base_url=BASE_URL,
        ))

    async def login(self, client, name):
        response = await client.post("/api/v1/login", json={"username": name, "password": PASSWORD})
        self.assertEqual(response.status_code, 200, response.text)
        self.assertIn("Secure", response.headers["set-cookie"])
        client.headers["X-CSRF-Token"] = response.json()["csrf"]

    async def new_host(self, name):
        response = await self.admin.post("/api/v1/admin/hosts", json={"name": name})
        self.assertEqual(response.status_code, 201, response.text)
        return response.json()

    async def sync(self, ids, host=None, run_id=None):
        response = await self.agent.post(
            "/agent/v1/sync", headers={"Authorization": "Bearer " + (host or self.host)["token"]},
            json={"run_id": run_id or self.run_id, "version": "test", "instances": None if ids is None else [
                {"local_id": key, "vm_index": str(index), "name": "同名实例", "state": "ready"}
                for index, key in enumerate(ids)
            ]},
        )
        self.assertEqual(response.status_code, 200, response.text)
        return response.json()["tasks"]

    async def instances(self, client):
        response = await client.get("/api/v1/instances")
        self.assertEqual(response.status_code, 200, response.text)
        return response.json()["items"]

    async def viewer(self, name):
        response = await self.admin.post("/api/v1/admin/users", json={"username": name, "password": PASSWORD})
        self.assertEqual(response.status_code, 201, response.text)
        viewer = await self.client()
        await self.login(viewer, name)
        return response.json()["id"], viewer

    async def grant(self, viewer_id, instance_id, method="PUT"):
        response = await self.admin.request(method, f"/api/v1/admin/users/{viewer_id}/grants/{instance_id}")
        self.assertEqual(response.status_code, 204, response.text)

    async def preview(self, client, instance_id):
        response = await client.post(f"/api/v1/instances/{instance_id}/previews")
        self.assertEqual(response.status_code, 201, response.text)
        return "/api/v1/previews/" + response.json()["id"]

    async def upload(self, task, sequence, color="red", host=None, data=None):
        if data is None:
            with io.BytesIO() as stream:
                Image.new("RGB", (20, 20), color).save(stream, "JPEG")
                data = stream.getvalue()
        response = await self.agent.put(
            "/agent/v1/instances/" + task["local_id"] + "/frame",
            headers={
                "Authorization": "Bearer " + (host or self.host)["token"],
                "Content-Type": "image/jpeg", "X-Capture-Task": task["id"],
                "X-Frame-Sequence": str(sequence),
            },
            content=data,
        )
        return response, data

    async def test_shared_preview_permissions_and_expiry(self):
        self.assertEqual(await self.sync(["vm0"]), [])
        device = (await self.instances(self.admin))[0]["id"]
        user_id, viewer = await self.viewer("viewer")
        self.assertEqual(await self.instances(viewer), [])
        self.assertEqual((await viewer.get("/api/v1/instances/" + device)).status_code, 404)
        self.assertEqual((await viewer.post(f"/api/v1/instances/{device}/previews")).status_code, 404)
        self.assertEqual((await self.agent.get("/api/v1/instances")).status_code, 401)
        await self.grant(user_id, device)
        preview_a = await self.preview(viewer, device)
        preview_b = await self.preview(viewer, device)
        tasks = await self.sync(["vm0"])
        self.assertEqual(len(tasks), 1)
        task = tasks[0]
        self.assertEqual((await self.agent.get(preview_a + "/frame")).status_code, 401)
        self.assertEqual((await self.admin.get(preview_a + "/frame")).status_code, 404)
        self.assertEqual((await viewer.get(preview_a + "/frame")).status_code, 204)
        invalid, _ = await self.upload(task, 1, data=b"not a jpeg")
        self.assertEqual(invalid.status_code, 415)
        oversized, _ = await self.upload(task, 1, data=b"x" * (512 * 1024 + 1))
        self.assertEqual(oversized.status_code, 413)
        uploaded, jpeg = await self.upload(task, 2)
        self.assertEqual(uploaded.status_code, 204)
        repeated, _ = await self.upload(task, 2, color="blue")
        self.assertEqual(repeated.status_code, 204)
        old, _ = await self.upload(task, 1)
        self.assertEqual(old.status_code, 409)
        for preview in (preview_a, preview_b):
            frame = await viewer.get(preview + "/frame")
            self.assertEqual(frame.content, jpeg)
            self.assertIn("no-store", frame.headers["cache-control"])
            self.assertGreater(int(frame.headers["X-Frame-TTL-Ms"]), 0)
        csrf = viewer.headers.pop("X-CSRF-Token")
        self.assertEqual((await viewer.put(preview_a)).status_code, 403)
        viewer.headers["X-CSRF-Token"] = csrf
        self.assertEqual((await viewer.delete(preview_a)).status_code, 204)
        self.assertEqual((await self.sync(["vm0"]))[0]["id"], task["id"])
        self.clock += 16
        self.assertEqual((await viewer.get(preview_b + "/frame")).status_code, 204)
        self.assertEqual((await viewer.put(preview_b)).status_code, 204)
        await self.grant(user_id, device, "DELETE")
        self.assertEqual((await viewer.get(preview_b + "/frame")).status_code, 404)
        self.assertEqual(await self.sync(["vm0"]), [])
        rejected, _ = await self.upload(task, 3)
        self.assertEqual(rejected.status_code, 409)

    async def test_dynamic_seventh_instance_and_host_isolation(self):
        ids = [f"vm{i}" for i in range(6)]
        await self.sync(ids)
        original = {row["vm_index"]: row["id"] for row in await self.instances(self.admin)}
        ids.append("vm6")
        await self.sync(ids)
        devices = await self.instances(self.admin)
        self.assertEqual(len(devices), 7)
        self.assertEqual({row["vm_index"]: row["id"] for row in devices[:6]}, original)
        seventh = devices[-1]["id"]
        viewer_id, viewer = await self.viewer("seventh-only")
        await self.grant(viewer_id, seventh)
        preview = await self.preview(viewer, seventh)
        task = (await self.sync(ids))[0]
        self.assertEqual(task["local_id"], "vm6")

        second = await self.new_host("试点二号")
        await self.sync(ids, second)
        self.assertEqual(len(await self.instances(self.admin)), 14)
        self.assertEqual([row["id"] for row in await self.instances(viewer)], [seventh])
        rejected, _ = await self.upload(task, 1, host=second)
        self.assertEqual(rejected.status_code, 409)

        response = await self.admin.delete(f"/api/v1/admin/hosts/{self.host['id']}/token")
        self.assertEqual(response.status_code, 204)
        rejected, _ = await self.upload(task, 1)
        self.assertEqual(rejected.status_code, 401)
        frame = await viewer.get(preview + "/frame")
        self.assertEqual(frame.status_code, 204)
        self.assertEqual(await self.sync(ids, second), [])
        statuses = await self.instances(self.admin)
        self.assertTrue(all(row["host_online"] == (row["host_id"] == second["id"]) for row in statuses))

    async def test_discovery_failure_rebuild_and_agent_restart(self):
        await self.sync(["old"])
        original = (await self.instances(self.admin))[0]["id"]
        viewer_id, viewer = await self.viewer("seat")
        await self.grant(viewer_id, original)
        preview = await self.preview(viewer, original)
        previous = (await self.sync(["old"]))[0]
        self.assertEqual(await self.sync(None), [])
        item = (await self.instances(viewer))[0]
        self.assertTrue(item["host_online"])
        self.assertEqual(item["state"], "unknown")
        self.assertEqual((await viewer.get(preview + "/frame")).status_code, 204)
        task = (await self.sync(["old"]))[0]
        self.assertNotEqual(task["id"], previous["id"])
        uploaded, _ = await self.upload(task, 8)
        self.assertEqual(uploaded.status_code, 204)
        self.run_id = uuid4().hex
        restarted = (await self.sync(["old"]))[0]
        self.assertNotEqual(task["id"], restarted["id"])
        uploaded, _ = await self.upload(restarted, 1)
        self.assertEqual(uploaded.status_code, 204)
        await self.sync(["rebuilt"])
        self.assertEqual((await self.instances(viewer))[0]["state"], "missing")
        self.assertEqual(len(await self.instances(viewer)), 1)
        self.assertEqual((await viewer.get(preview + "/frame")).status_code, 204)
        self.clock += 21
        self.assertEqual((await viewer.get(preview + "/frame")).status_code, 404)


if __name__ == "__main__":
    unittest.main()
