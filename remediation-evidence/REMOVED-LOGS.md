# Removed local run logs

The raw local test logs and JSON-line streams of these campaigns were removed
from the tracked tree because they carried local machine paths and throwaway
test secrets. Reports, records and checksum manifests are unchanged; checksum
entries that name a removed file can be verified against the Git history at
commit `d3698deea645acf9d1e43f276f13eff0527bcd05`.
