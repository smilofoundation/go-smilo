# eth/downloader: TestSkeletonSyncRetrievals waits for its counters

**TLDR:** a timing flake of upstream's test, reproduced and fixed. **No change of the node: only the test file.**

## The problem

- `TestSkeletonSyncRetrievals` failed in the run of `ci` on `master` after the merge of go-ethereum 1.10.17 (`687ad11cb`; the pull request run of the same code passed): "served headers mismatch" and "dropped peers mismatch".
- The test waits until the saved subchains are the expected ones, then reads the counters of served headers and dropped peers once. The subchains are saved before the last request of the cycle is counted, and a peer is dropped when a request is answered too late, so on a loaded machine the counters are read too early: `have 512, want 611` served headers, `have 0, want 1` dropped peers.
- Reproduced: with six batches of 20 runs at the same time, 4 of 6 batches failed (the messages above, in tests 4, 6 and 7).

## The change

- The test waits for the counters as well (served and dropped, 5 seconds at most, polled every 10 ms), for the middle state and for the end state. The values it expects are those of upstream.

## Verified

- Six batches of 20 runs at the same time: before the change 4 of 6 batches failed, after it 0 of 6 (120 runs).
- `go vet` of the package.

## Not verified

- The other upstream timing tests (`TestMultiSyncManyUselessWithLowTimeout` of the snap protocol and others) are not touched here.
