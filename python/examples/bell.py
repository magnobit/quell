"""Run Bell and inspect its checked export using the local Quell SDK."""
from argparse import ArgumentParser

from quell_sdk import QuellClient


def main() -> None:
    parser = ArgumentParser(description=__doc__)
    parser.add_argument("executable")
    parser.add_argument("--sha256")
    args = parser.parse_args()
    client = QuellClient(args.executable, expected_sha256=args.sha256)
    bell = "H 0\nCNOT 0 1\n"
    print(client.convert(bell)["qasm"])
    result = client.run(bell + "MEASURE\n", seed="42")
    print(result["counts"])


if __name__ == "__main__":
    main()
