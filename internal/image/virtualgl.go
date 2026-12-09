package image

// VirtualGL renders the OpenGL of apps on an X server without a GPU, such
// as Xpra's, on the GPU of a VM with a virgl GPU (vglrun -d egl). pvm
// installs the project's own release deb, pinned here; Ubuntu and Debian do
// not package VirtualGL.
const (
	VirtualGLDeb    = "virtualgl_3.1.5_amd64.deb"
	virtualGLURL    = "https://github.com/VirtualGL/virtualgl/releases/download/3.1.5/" + VirtualGLDeb
	virtualGLSHA256 = "df3f7788ce41b182a47c0d298e5cd6d2d63579522cb41825970b7726e825485e"
	// virtualGLKeyFingerprint pins "The VirtualGL Project (Signing key
	// for official binaries)", which signs the release debs.
	virtualGLKeyFingerprint = "AE1A7BA4EFFF9A9987E1474C4BACCAB36E7FE9A1"
	virtualGLKeyURL         = "https://raw.githubusercontent.com/VirtualGL/repo/main/VGL-GPG-KEY"
)

// VirtualGLInstallScript installs VirtualGL, and acl for setfacl, which
// gives the VM user the render node. It runs as root under bash and fails
// unless the deb has the pinned SHA256 and a valid signature from the
// pinned key.
const VirtualGLInstallScript = gpgCurlScript + `export DEBIAN_FRONTEND=noninteractive
vgl=$(mktemp -d)
trap 'rm -rf "$vgl"' EXIT
fetch() { curl -fsSL --retry 3 --connect-timeout 20 --max-time 300 -o "$vgl/$2" "$1"; }
fetch ` + virtualGLURL + ` ` + VirtualGLDeb + `
fetch ` + virtualGLURL + `.sig ` + VirtualGLDeb + `.sig
fetch ` + virtualGLKeyURL + ` vgl.asc
echo "` + virtualGLSHA256 + `  $vgl/` + VirtualGLDeb + `" | sha256sum -c --quiet || { echo "` + VirtualGLDeb + ` does not have the pinned SHA256" >&2; exit 1; }
export GNUPGHOME="$vgl/gnupg"
mkdir -m 700 "$GNUPGHOME"
gpg --batch --quiet --import "$vgl/vgl.asc" 2>/dev/null
gpg --batch --status-fd 1 --verify "$vgl/` + VirtualGLDeb + `.sig" "$vgl/` + VirtualGLDeb + `" 2>/dev/null | grep -q "^\[GNUPG:\] VALIDSIG ` + virtualGLKeyFingerprint + ` " || { echo "` + VirtualGLDeb + ` is not signed by ` + virtualGLKeyFingerprint + `" >&2; exit 1; }
chmod 755 "$vgl"
chmod 644 "$vgl/` + VirtualGLDeb + `"
apt-get -q -o DPkg::Lock::Timeout=300 update
apt-get -q -o DPkg::Lock::Timeout=300 install -y --no-install-recommends "$vgl/` + VirtualGLDeb + `" acl
`
