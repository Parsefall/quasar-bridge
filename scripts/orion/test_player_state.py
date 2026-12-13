"""State and resume tests, no account, sound, geckodriver or network required."""
import unittest
from unittest.mock import patch

from firefox_player import Firefox
from youtube_player import Desktop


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
        self.assertEqual(results, [{"status": "playing", "video": browser.video,
                                    "title": "Artist and title", "channel": "Official",
                                    "chapter": "Round 2", "position": 124.5, "duration": 290}])

    def test_resume_rejects_bad_bookmarks_before_open(self):
        desktop = Desktop(None, None, False)
        for video, position in (("bad", 10), ("https://bad", 5),
                                ("A9b_12-c3De", -1), ("A9b_12-c3De", True),
                                ("A9b_12-c3De", float("nan")), ("A9b_12-c3De", 604800)):
            with self.assertRaises(ValueError):
                desktop.open(video=video, position=position)


if __name__ == "__main__":
    unittest.main()
