# Reproducible agent image (linux/amd64): the agent binary, cross-compiled by
# scripts/build.sh with reproducible leak-free flags, shipped on the pinned
# distroless base with no shell and no package manager. The image DIGEST is what
# a signed card's `artifact` pins; scripts/build-image.sh builds it with
# `podman build --timestamp 0` so the digest reproduces. The base is pinned by
# digest; the other reproducibility knobs are the podman/buildah version and the
# binary file mode, both fixed by build-image.sh.
#
# The binary is cross-compiled on the host and only COPY'd here, so the image
# build never compiles and never emulates a foreign-arch toolchain (an amd64
# in-image compile on arm64 hangs the emulated Go compiler). The build context is
# a staging dir holding just the binary named `agent`.
#
# refspawn runs this image and supplies the agent's `-socket <path>` argument, so
# the entrypoint carries none itself.
FROM gcr.io/distroless/static-debian12@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY agent /agent
ENTRYPOINT ["/agent"]
