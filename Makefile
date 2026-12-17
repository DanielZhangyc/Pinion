.PHONY: dev build release build-bundled release-bundled notarize verify-runtime test vet check fmt assets icon
.DEFAULT_GOAL := dev

MINGW_CC ?= x86_64-w64-mingw32-gcc
BOOTSTRAP := internal/launch/assets/endfield-bootstrap.exe
HPATCH := internal/download/assets/pinion-hpatch
HPATCH_SOURCE := third_party/hdiffpatch/HPatch

assets: $(BOOTSTRAP) $(HPATCH)

$(HPATCH): tools/hpatch/main.c $(wildcard $(HPATCH_SOURCE)/*.h) $(HPATCH_SOURCE)/hpatch_mt/hpatch_mt.h $(HPATCH_SOURCE)/patch.c Makefile
	mkdir -p $(@D)
	xcrun clang -arch arm64 -mmacosx-version-min=15.0 -std=c11 -O2 -Wall -Wextra -Wno-unused-parameter -D_IS_USED_MULTITHREAD=0 -D_HPATCH_IS_USED_MULTITHREAD=0 -I$(HPATCH_SOURCE) tools/hpatch/main.c $(HPATCH_SOURCE)/patch.c -o $@.tmp
	codesign --force --sign - $@.tmp
	mv $@.tmp $@

$(BOOTSTRAP): tools/endfield-bootstrap/main.c Makefile
	mkdir -p $(@D)
	direnv exec . $(MINGW_CC) -std=c11 -O2 -Wall -Wextra -Werror -municode -fno-ident -frandom-seed=gryph-endfield-bootstrap-v3 -Wl,--no-insert-timestamp $< -o $@.tmp -lshlwapi
	mv $@.tmp $@

verify-runtime:
	direnv exec . bash tools/package-macos.sh verify

dev: verify-runtime assets
	direnv exec . go tool mygo dev
	direnv exec . bash tools/package-macos.sh dev-check

icon:
	sips -s format png assets/icon.svg --out resources/icon.png

build release: verify-runtime assets icon
	direnv exec . bash tools/package-macos.sh $@

build-bundled release-bundled: assets icon
	direnv exec . bash tools/package-macos.sh $@

notarize: verify-runtime
	direnv exec . bash tools/package-macos.sh notarize

test: assets
	direnv exec . go test ./...

vet: assets
	direnv exec . go vet ./...
	direnv exec . go tool mygo vet .

check: test vet

fmt:
	direnv exec . go fmt ./...
