"""The foreground fixture verifier must never execute arbitrary model code."""
import importlib.util
from pathlib import Path
import unittest

spec = importlib.util.spec_from_file_location('development_e2e', Path(__file__).with_name('development-e2e.py'))
fixture = importlib.util.module_from_spec(spec)
spec.loader.exec_module(fixture)


class DevelopmentFixtureGuardTests(unittest.TestCase):
    def test_only_expected_arithmetic_source_is_accepted(self):
        self.assertEqual(fixture.checked_source(fixture.AFTER.encode()), fixture.AFTER)
        formatted = b'package mathfix\nfunc Add(a,b int) int { return a+b }\n'
        self.assertEqual(fixture.checked_source(formatted), formatted.decode())

    def test_imports_initializers_directives_and_additional_code_are_rejected(self):
        unsafe = [
            fixture.BEFORE,
            fixture.AFTER + '\nfunc init() {}\n',
            fixture.AFTER.replace('package mathfix', 'package mathfix\nimport "os"'),
            '//go:linkname injected target\n' + fixture.AFTER,
            fixture.AFTER.replace('a + b', 'sideEffect()'),
            fixture.AFTER + '\x00',
        ]
        for code in unsafe:
            with self.subTest(source=code):
                with self.assertRaises(AssertionError):
                    fixture.checked_source(code.encode())

    def test_non_utf8_is_rejected(self):
        with self.assertRaises(UnicodeDecodeError):
            fixture.checked_source(b'\xff')


if __name__ == '__main__':
    unittest.main()
