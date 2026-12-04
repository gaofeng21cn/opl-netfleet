#!/usr/bin/env python3
"""Build and verify signed opl-netfleet rule-bundle.v1 artifacts."""

from __future__ import annotations

import argparse
from datetime import datetime, timezone
import hashlib
import json
from pathlib import Path
import sys

import netfleet_usign


SCHEMA = "opl-netfleet-rule-bundle.v1"


def canonical_json_bytes(obj: object) -> bytes:
    return json.dumps(obj, ensure_ascii=False, sort_keys=True, separators=(",", ":")).encode("utf-8")


def sha256_hex(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def build_bundle(
    config_root: Path,
    bundle_version: str,
    min_netfleet_version: str = "0.9.50",
    published_at: str | None = None,
) -> dict[str, object]:
    config_root = Path(config_root)
    base_obj = json.loads((config_root / "policy-sources" / "base-v2.json").read_text(encoding="utf-8"))
    lock_obj = json.loads((config_root / "rulesets.lock.json").read_text(encoding="utf-8"))
    probes_obj = json.loads((config_root / "probes.v1.json").read_text(encoding="utf-8"))
    direct_obj = json.loads((config_root / "direct-cdn.v1.json").read_text(encoding="utf-8"))

    ts = published_at or datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    return {
        "schema": SCHEMA,
        "bundle_version": bundle_version,
        "published_at": ts,
        "min_netfleet_version": min_netfleet_version,
        "artifacts": {
            "base_policy_source": {
                "rel_path": "policy-sources/base-v2.json",
                "sha256": sha256_hex(canonical_json_bytes(base_obj)),
            },
            "rulesets_lock": {
                "rel_path": "rulesets.lock.json",
                "sha256": sha256_hex(canonical_json_bytes(lock_obj)),
            },
            "probes": {
                "rel_path": "probes.v1.json",
                "sha256": sha256_hex(canonical_json_bytes(probes_obj)),
            },
            "direct_cdn": {
                "rel_path": "direct-cdn.v1.json",
                "sha256": sha256_hex(canonical_json_bytes(direct_obj)),
            },
        },
        "payloads": {
            "base_policy_source": base_obj,
            "rulesets_lock": lock_obj,
            "probes": probes_obj,
            "direct_cdn": direct_obj,
        },
    }


def write_signed_bundle(
    config_root: Path,
    out_path: Path,
    bundle_version: str,
    private_key_pem: Path | None = None,
    min_netfleet_version: str = "0.9.50",
    published_at: str | None = None,
) -> tuple[Path, Path | None]:
    doc = build_bundle(
        config_root=config_root,
        bundle_version=bundle_version,
        min_netfleet_version=min_netfleet_version,
        published_at=published_at,
    )
    out_path = Path(out_path)
    out_path.parent.mkdir(parents=True, exist_ok=True)
    raw = json.dumps(doc, ensure_ascii=False, indent=2) + "\n"
    out_path.write_text(raw, encoding="utf-8")
    sig_path: Path | None = None
    if private_key_pem is not None:
        sig_path = Path(str(out_path) + ".sig")
        netfleet_usign.sign_file(
            Path(private_key_pem),
            out_path,
            sig_path,
            comment=f"opl-netfleet rule-bundle {bundle_version}",
        )
    return out_path, sig_path


def verify_signed_bundle(bundle_path: Path, sig_path: Path, pub_path: Path) -> bool:
    if not netfleet_usign.verify_file(pub_path, bundle_path, sig_path):
        return False
    doc = json.loads(Path(bundle_path).read_text(encoding="utf-8"))
    if doc.get("schema") != SCHEMA:
        return False
    artifacts = doc.get("artifacts", {})
    payloads = doc.get("payloads", {})
    for key in ("base_policy_source", "rulesets_lock", "probes", "direct_cdn"):
        if key not in artifacts or key not in payloads:
            return False
        want = artifacts[key].get("sha256")
        got = sha256_hex(canonical_json_bytes(payloads[key]))
        if want != got:
            return False
    return True


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="cmd", required=True)

    p_build = sub.add_parser("build")
    p_build.add_argument("--config-root", type=Path, required=True)
    p_build.add_argument("--out", type=Path, required=True)
    p_build.add_argument("--version", required=True)
    p_build.add_argument("--min-netfleet-version", default="0.9.50")
    p_build.add_argument("--published-at", default=None)
    p_build.add_argument("--key", type=Path, default=None)

    p_verify = sub.add_parser("verify")
    p_verify.add_argument("--bundle", type=Path, required=True)
    p_verify.add_argument("--sig", type=Path, required=True)
    p_verify.add_argument("--pub", type=Path, required=True)

    args = parser.parse_args()
    if args.cmd == "build":
        write_signed_bundle(
            config_root=args.config_root,
            out_path=args.out,
            bundle_version=args.version,
            private_key_pem=args.key,
            min_netfleet_version=args.min_netfleet_version,
            published_at=args.published_at,
        )
        return 0
    if args.cmd == "verify":
        if not verify_signed_bundle(args.bundle, args.sig, args.pub):
            sys.stderr.write("rule-bundle verification failed\n")
            return 1
        return 0
    return 1


if __name__ == "__main__":
    raise SystemExit(main())
