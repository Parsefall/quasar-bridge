"""State and resume tests, no account, sound, geckodriver or network required."""
import unittest
from unittest.mock import patch, Mock
import time

from firefox_player import Firefox
from vk_player import visit_music
from youtube_player import Desktop, PAUSE_SECONDS


class StateTest(unittest.TestCase):
    def test_metadata_during_playback(self):
        with patch("firefox_player.local_port", return_value=1234):
            browser = Firefox(None)
        browser.video = "A9b_12-c3De"
        results = []
        browser.seek("@state", results.append)
        browser.navigate({"seconds": 124.5, "length": 290, "active": True,
                          "chapters": ["0:00 Start", "2:00 Round 2", "3:00 Round 3"],
                          "title": "Artist and title", "channel": "Official"})
        self.assertEqual(results, [{"status": "playing", "video": browser.video, "vk": "",
                                    "title": "Artist and title", "channel": "Official",
                                    "chapter": "Round 2", "position": 124.5, "duration": 290}])

    def test_vk_invalid_search_does_not_navigate(self):
        browser = Mock()
        for term in (None, 42, "", "   ", "a"*161, "https://example.com", "a\nb"):
            with self.assertRaises(ValueError):
                visit_music(browser, term, None)
        browser.request.assert_not_called()

    def test_vk_bookmark_preserves_search_and_position(self):
        with patch("firefox_player.local_port", return_value=1234):
            browser = Firefox(None)
        browser.video, browser.vk = "123456789ab", "artist song"
        browser.mode, browser.index = "album", 4
        results = []
        browser.seek("@bookmark", results.append)
        browser.navigate({"seconds": 32.5, "length": 290, "active": True,
                          "title": "Artist — Song", "chapters": []})
        self.assertEqual(results, [{"status": "playing", "video": browser.video,
                                    "vk": "artist song", "mode": "album", "index": 4,
                                    "title": "Artist — Song",
                                    "channel": "", "chapter": "", "position": 32.5, "duration": 290}])
        self.assertGreater(browser.park_until, time.monotonic())

    @patch("youtube_player.threading.Timer")
    def test_idle_deadline_and_explicit_close(self, timer):
        self.assertEqual(PAUSE_SECONDS, 1200)
        desktop = Desktop(None, None, False)

        def pause():
            browser = desktop.browser = Mock(video="A9b_12-c3De", park_until=time.monotonic()+3)
            desktop.reader = Mock()
            desktop.reader.is_alive.return_value = False
            desktop.stop(allow_idle=True)
            self.assertIs(desktop.idle, browser)
            self.assertEqual(timer.call_args.args[0], 1200)
            browser.close.assert_not_called()
            return browser

        first = pause()
        self.assertIs(desktop.take_idle(first.video), first)
        timer.return_value.cancel.assert_called_once()
        desktop.expire(first)
        first.close.assert_not_called()
        second = pause()
        desktop.expire(first)
        second.close.assert_not_called()
        desktop.close_idle("00000000000")
        second.close.assert_not_called()
        desktop.close_idle(second.video)
        second.close.assert_called_once()
        last = pause()
        timer.call_args.args[1](*timer.call_args.kwargs["args"])
        last.close.assert_called_once()
        self.assertIsNone(desktop.idle)

    @patch("firefox_player.change_track")
    def test_vk_tracks_keep_order_and_single_tracks_end(self, change):
        with patch("firefox_player.local_port", return_value=1234):
            browser = Firefox(None)
        browser.vk, browser.mode = "track", "track"
        self.assertFalse(browser.step(1, automatic=True))
        change.assert_not_called()
        browser.mode = "album"

        def go(b, target):
            b.index = target
            return True

        change.side_effect = go
        self.assertTrue(browser.step(1, automatic=True))
        self.assertEqual(browser.index, 1)
        self.assertTrue(browser.step(-1))
        self.assertEqual(browser.index, 0)
        self.assertFalse(browser.history)

    def test_queue_action_arriving_between_polls(self):
        with patch("firefox_player.local_port", return_value=1234):
            browser = Firefox(None)
        results = []
        browser.seek("@next", results.append)
        browser.navigate({"seconds": 1.5, "length": 240, "active": True})
        with patch.object(browser, "step", return_value=True) as step:
            self.assertTrue(browser.transport())
            step.assert_called_once_with(1)
        self.assertEqual(results, ["moved"])

    def test_resume_rejects_bad_bookmarks_before_open(self):
        desktop = Desktop(None, None, False)
        for video, position in (("bad", 10), ("https://bad", 5),
                                ("A9b_12-c3De", -1), ("A9b_12-c3De", True),
                                ("A9b_12-c3De", float("nan")), ("A9b_12-c3De", 604800)):
            with self.assertRaises(ValueError):
                desktop.open(video=video, position=position)


if __name__ == "__main__":
    unittest.main()
