#!/usr/bin/env python3
"""Print a strong random keystore password (stdout only; redirect it into a 0600 file, never echo it)."""
import secrets
import string

alphabet = string.ascii_letters + string.digits
print("".join(secrets.choice(alphabet) for _ in range(32)))
