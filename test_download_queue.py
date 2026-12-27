"""Queue order, priority and disk space of the Telegram downloads."""
import asyncio
import shutil
import tempfile
import threading
import types
import unittest
from pathlib import Path
from unittest.mock import patch

from test_v432_oneclick import app

Usage = types.SimpleNamespace
GB = 1024 ** 3


class QueueTests(unittest.TestCase):
    def setUp(self):
        b = self.b = app.TelegramBackend.__new__(app.TelegramBackend)
        b.client = types.SimpleNamespace(is_connected=lambda: True)
        b.entity = object()
        b.dialog = types.SimpleNamespace(name="Videojuegos")
        b.state_lock = threading.RLock()
        b.jobs, b.pending_downloads, b.download_cancel_events = {}, [], {}
        b.topic_id = None
        b._save_pending_downloads = lambda: None
        b.items = [{"id": i, "name": f"{name}.zip", "game": name, "size": 10}
                   for i, name in ((1, "A"), (2, "B"), (3, "C"))]
        b.item_by_id = {item["id"]: item for item in b.items}
        self.started, self.release = [], {}

        async def fake(job_id, ids):
            self.started.append(ids[0])
            b.jobs[job_id]["status"] = "downloading"
            gate = self.release[ids[0]] = asyncio.Event()
            while not gate.is_set():
                if b.download_cancel_events[job_id].is_set():
                    job = b.jobs[job_id]
                    if job.pop("_requeue_requested", False):
                        b.download_cancel_events[job_id] = threading.Event()
                        job["status"] = "queued"
                    else:
                        job["status"] = "paused" if job.get("_pause_requested") else "cancelled"
                    return
                await asyncio.sleep(0.001)
            b.jobs[job_id]["status"] = "done"
        b._download_job = fake

    def run_async(self, coro):
        with tempfile.TemporaryDirectory() as folder:
            with patch.object(app, "default_download_folder", return_value=Path(folder)):
                asyncio.run(asyncio.wait_for(coro, 10))

    async def settle(self, expected):
        for _ in range(500):
            if self.started == expected:
                return
            await asyncio.sleep(0.002)
        self.assertEqual(self.started, expected)

    def test_one_at_a_time_in_order(self):
        async def run():
            for i in (1, 2, 3):
                await self.b.start_download([i])
            await self.settle([1])
            await asyncio.sleep(0.02)
            self.assertEqual(self.started, [1])
            states = [job["running"] for job in self.b.jobs_snapshot().values()]
            self.assertEqual(states, [True, False, False])
            self.release[1].set()
            await self.settle([1, 2])
            self.release[2].set()
            await self.settle([1, 2, 3])
            self.release[3].set()
        self.run_async(run())

    def test_priority_interrupts_and_the_first_one_continues_later(self):
        async def run():
            first = await self.b.start_download([1])
            await self.b.start_download([2])
            third = await self.b.start_download([3])
            await self.settle([1])
            await self.b.prioritize_download(third)
            await self.settle([1, 3])
            self.assertEqual(self.b.jobs[first]["status"], "queued")
            self.assertEqual(self.b.pending_downloads[0]["ids"], [3])
            self.release[3].set()
            await self.settle([1, 3, 1])
            with self.assertRaisesRegex(ValueError, "cola"):
                await self.b.prioritize_download(first)
            self.release[1].set()
            await self.settle([1, 3, 1, 2])
            self.release[2].set()
        self.run_async(run())

    def test_waiting_jobs_can_be_paused_or_cancelled(self):
        async def run():
            await self.b.start_download([1])
            second = await self.b.start_download([2])
            third = await self.b.start_download([3])
            await self.settle([1])
            self.b.pause_download(second)
            self.b.cancel_download(third)
            self.assertEqual(self.b.jobs[second]["status"], "paused")
            self.assertEqual(self.b.jobs[third]["status"], "cancelled")
            self.assertEqual([r["ids"] for r in self.b.pending_downloads], [[1], [2]])
            self.release[1].set()
            await asyncio.sleep(0.05)
            self.assertEqual(self.started, [1])
        self.run_async(run())

    def test_finished_downloads_can_be_removed(self):
        b = self.b
        failed, other = {"ids": [2]}, {"ids": [3]}
        b.pending_downloads = [failed, other]
        b.jobs = {"done": {"status": "done"}, "failed": {"status": "error", "pending_record": failed},
                  "cancelled": {"status": "cancelled"}, "closing": {"status": "done", "_running": True},
                  "paused": {"status": "paused", "pending_record": other}, "moving": {"status": "downloading"}}
        self.assertEqual(b.clear_downloads("done"), 1)
        self.assertNotIn("done", b.jobs)
        for busy in ("paused", "moving", "closing", "unknown"):
            with self.assertRaisesRegex(ValueError, "lista"):
                b.clear_downloads(busy)
        self.assertEqual(b.clear_downloads(), 2)
        self.assertEqual(sorted(b.jobs), ["closing", "moving", "paused"])
        self.assertEqual(b.pending_downloads, [other])


class SpaceTests(unittest.TestCase):
    def setUp(self):
        self.folder = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.folder, True)

    def check(self, items, free, **kw):
        with patch.object(app.shutil, "disk_usage", return_value=Usage(free=free)):
            app.check_download_space(items, self.folder / "missing", **kw)

    def test_blocks_only_what_cannot_fit(self):
        archive = [{"name": "a.rar", "game": "A", "size": 10 * GB}]
        plain = [{"name": "a.iso", "game": "A", "size": 10 * GB}]
        with self.assertRaisesRegex(RuntimeError, "No hay espacio suficiente"):
            self.check(archive, 9 * GB, force=True)
        with self.assertRaises(app.LowDiskSpace):
            self.check(archive, 15 * GB)
        self.check(archive, 15 * GB, force=True)
        self.check(plain, 15 * GB)
        self.check(archive, 25 * GB)
        with self.assertRaisesRegex(RuntimeError, "No hay espacio suficiente"):
            self.check(plain, 15 * GB, reserved=8 * GB)

    def test_stored_parts_are_not_counted_twice(self):
        item = {"name": "a.iso", "game": "A", "size": 1000}
        target = self.folder / app.game_folder_for_item(item)
        target.mkdir()
        (target / "a.iso.part").write_bytes(b"x" * 1000)
        self.assertEqual(app.download_space_needed([item], self.folder), (0, 0))


if __name__ == "__main__":
    unittest.main()
