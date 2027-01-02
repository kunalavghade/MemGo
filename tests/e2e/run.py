import sys
import time
import unittest
from pathlib import Path

GREEN, RED, YELLOW, PLAIN = "\033[32m", "\033[31m", "\033[33m", "\033[0m"


class Report(unittest.TestResult):
    def __init__(self):
        super().__init__()
        self.passed = 0
        self.group = ""

    def startTest(self, test):
        super().startTest(test)
        self.started = time.monotonic()
        if type(test).__name__ != self.group:
            self.group = type(test).__name__
            note = getattr(test, "note", "")
            print(f"\n{self.group}" + (f" ({note})" if note else ""))

    def line(self, colour, mark, test, note=""):
        name = test._testMethodName.removeprefix("test_").replace("_", " ")
        print(f"  {colour}{mark}{PLAIN} {name} ({time.monotonic() - self.started:.1f}s){note}", flush=True)

    def addSuccess(self, test):
        self.passed += 1
        self.line(GREEN, "pass", test)

    def addSkip(self, test, reason):
        super().addSkip(test, reason)
        self.line(YELLOW, "skip", test, f" {reason}")

    def addFailure(self, test, err):
        super().addFailure(test, err)
        self.line(RED, "FAIL", test)

    def addError(self, test, err):
        super().addError(test, err)
        self.line(RED, "FAIL", test)


def main():
    loader = unittest.TestLoader()
    if len(sys.argv) > 1:
        loader.testNamePatterns = [f"*{sys.argv[1]}*"]
    suite = loader.discover(str(Path(__file__).parent))
    report = Report()
    started = time.monotonic()
    suite.run(report)
    problems = report.failures + report.errors
    for test, trace in problems:
        print(f"\n{RED}{test}{PLAIN}\n{trace}")
    colour = RED if problems or not report.passed else GREEN
    print(f"\n{colour}{report.passed} passed, {len(problems)} failed, {len(report.skipped)} skipped in {time.monotonic() - started:.0f}s{PLAIN}")
    return 0 if colour == GREEN else 1


if __name__ == "__main__":
    sys.exit(main())
