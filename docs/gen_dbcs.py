"""Run python3 docs/gen_dbcs.py [directory of cached ICU mappings] from repo root."""
import hashlib
import pathlib
import re
import sys
import urllib.request

base = "https://raw.githubusercontent.com/unicode-org/icu/release-76-1/icu4c/source/data/mappings/"
sources = {'ibm-930_P120-1999.ucm': '51e7b5af43c6306940f6bb98d4bdf53ff9d77939231b62f7905f99d41a771da2', 'ibm-933_P110-1995.ucm': '344b1ede8f647d96da0e74917cf79dc267b644165b46ede393d35bca53bb420c', 'ibm-935_P110-1999.ucm': '72b44ad1aa71d46e764a5966d96f443f12ba04db9716234fc62ebe974f2d4ff5', 'ibm-937_P110-1999.ucm': '5547aa76e84ad8a3e365e2b9dc2678e5c19f97f6f2e7009c649d2f3930872b87', 'ibm-939_P120-1999.ucm': '5e449e6abdda67c8ea8d55b348724a5004a835df775bf585428cbdc4edff43af'}
with open("internal/codepage/dbcs_tables.go", "w") as out:
    print("// Code generated from Unicode ICU release-76-1 by docs/gen_dbcs.py. DO NOT EDIT.", file=out)
    print("// See docs/UNICODE-LICENSE.txt.\n\npackage codepage\n", file=out)
    for name, digest in sources.items():
        data = (pathlib.Path(sys.argv[1], name).read_bytes() if len(sys.argv)>1
                else urllib.request.urlopen(base+name, timeout=30).read())
        if hashlib.sha256(data).hexdigest() != digest:
            raise ValueError(name)
        print("const table"+name[4:7]+" = "+'"', end="", file=out)
        for u, a, b, flag in re.findall(r"^<U([0-9A-F]+)> +\\x(..)(?:\\x(..))? \|([03])", data.decode(), re.M):
            if int(a,16) >= 64:
                record = bytes.fromhex((a+b if b else "00"+a)+u+"0"+flag)
                print("".join("\\x%02x" % v for v in record), end="", file=out)
        print('"', file=out)
