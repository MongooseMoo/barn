<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and repair the checkpoint I/O buffering issue. | Evidence: counted file I/O and verified identical checkpoint bytes and loaded records.
- [ ] Publish, verify CI, merge and confirm issue disposition.

# Issue 1432

## Goal

Reduce checkpoint reader and writer I/O calls while preserving the format.

## State

`loadDatabase` reads a file through the default 4 KiB `bufio.Reader`, and
`NewWriter` uses the default 4 KiB `bufio.Writer` for checkpoint output.
`readLineBytes` returns the reader's buffer for ordinary records, but
clones and appends fragments after `ErrBufferFull`. The format routes for
strings and verb source pay that cost even when the record could fit a
moderately sized checkpoint buffer.

Compare 4 KiB, 64 KiB, and 256 KiB with ordinary short records and long
property and program lines. Count calls into the OS file API and preserve
byte-for-byte serialization with the prospective size.

## Measurement

Five runs used a 1.47 MB temporary checkpoint, 256 objects, short
records, 8 KiB and 96 KiB property values, and 12 KiB verb source lines.
File reads per load were 433, 28, and 6 at 4, 64, and 256 KiB. File
writes were 360, 23, and 6. Median load time was 3.242, 1.547, and
1.213 ms. Median write time was 1.503, 0.375, and 0.327 ms. At
256 KiB, allocation on load fell from about 5.73 MB to 1.17 MB.
The writer used about 258 KB more per checkpoint for its buffer.
These are counts at the OS file interface. Raw samples are in
`G:/barn-sol-campaign/evidence/1432/buffers.txt`.

Use 256 KiB for checkpoint readers and writers. It fits the measured
long records while further reducing file calls relative to 64 KiB.
The small roundtrip used 30 file writes on the old code and one after the
change. It compares exact bytes with a 4 KiB writer and reloads the long
property and verb source with the production reader.

## Next step

Publish and verify the PR, including checkpoint restart and workstation
Toast checks.
