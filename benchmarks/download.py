import argparse
import sys
import urllib.request
from pathlib import Path

DATA_DIR = Path(__file__).resolve().parent / "data"

DATASETS = {
    "locomo": (
        "locomo10.json",
        "https://raw.githubusercontent.com/snap-research/locomo/main/data/locomo10.json",
    ),
    "longmemeval": (
        "longmemeval_oracle.json",
        "https://huggingface.co/datasets/xiaowu0162/longmemeval-cleaned/resolve/main/longmemeval_oracle.json",
    ),
}


def download_file(name: str, url: str, dest: Path, force: bool) -> None:
    if dest.exists() and not force:
        print(f"[skip] {name} already exists at {dest} ({dest.stat().st_size} bytes)")
        return
    dest.parent.mkdir(parents=True, exist_ok=True)
    print(f"[download] {name} from {url}")
    urllib.request.urlretrieve(url, dest)
    print(f"[done] saved {dest} ({dest.stat().st_size} bytes)")


def main() -> int:
    parser = argparse.ArgumentParser(description="Download LoCoMo and LongMemEval benchmark datasets.")
    parser.add_argument("--dataset", choices=["locomo", "longmemeval", "all"], default="all")
    parser.add_argument("--force", action="store_true")
    args = parser.parse_args()

    targets = list(DATASETS.keys()) if args.dataset == "all" else [args.dataset]
    for target in targets:
        filename, url = DATASETS[target]
        download_file(target, url, DATA_DIR / filename, args.force)
    return 0


if __name__ == "__main__":
    sys.exit(main())
