# Spellcheck provider

## Goal

Verify optional spellcheck registration and historical Aspell behavior, then correct any confirmed stub.

## Findings

The normal catalog currently registers the two-word implementation as Core. The catalog uses descriptor positions as bytecode IDs, so dropping its slot would reassign downstream IDs. Stored stock Toast receipts show builds both with and without Aspell, and the checked Toast source uses an en_US speller with a full suggestion enumeration.

The canonical Debian WSL environment presently returns an I/O error trying to execute dpkg-query. Windows has no Aspell program on PATH. An optional native build can leave unbacked profiles honest without shifting IDs.

## Change and verification

The `aspell` build tag and cgo select a process-lifetime en_US provider. Registration, compilation, feature advertisement and function introspection all read the same filtered registry. The disabled variant leaves a vacant historical slot. The tagged provider initializes once, drops failed initialization, and serializes check and complete suggestion enumeration. The normal Windows focused test returned `ok github.com/MongooseMoo/barn/builtins 0.201s`, and a tagged build with cgo off returned `ok github.com/MongooseMoo/barn/builtins 0.232s` on the same test.

The existing cross-engine CI lane already installs the Aspell library and headers on Github-hosted runners. It installs the English dictionary alongside them and one matrix session runs the tagged focused test with Go's race detector. That enabled run remains pending publication.

The pinned suite's `function_info_spellcheck_signature` assertion is unconditional and the workflow shards include its audit directory. Stock conformance uses a tagged Barn build with Aspell and English dictionary provisioned on GitHub-hosted images, matching that oracle profile. Default Windows registry coverage passed ten race repetitions (`ok github.com/MongooseMoo/barn/builtins 2.072s`).

The untagged hosted Test step found assumptions about all Core descriptors being callable, and the compiler's historic ID digest excluded the vacant slot. Compiler availability remains separate from the named slots used in its ABI digest, preserving legacy bytecode. The dispatch test still explicitly installs every controlled stub, and the protection test recognizes a vacant ID. Structured compiler fixtures retain their choice positions and argument generation, substituting tostr only when an Aspell-free build selects the spellcheck slot. Focused ordinary tests passed for builtins (0.224s), vm (0.205s), and internal/fuzzseed (0.199s). The hosted generated report was inspected without replaying it.
