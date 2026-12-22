#!/usr/bin/env python3
"""Restricted unsigned Windows CUDA test assembler (not the production channel)."""
import importlib.util
from pathlib import Path
import sys

sys.dont_write_bytecode = True
_path = Path(__file__).resolve().with_name("pack-windows-cuda-release.py")
_spec = importlib.util.spec_from_file_location("aetherhub_cuda_assembly", _path)
_builder = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(_builder)

if __name__ == "__main__":
    raise SystemExit(_builder.main(unsigned_test=True))
