if dpkg -s claude-desktop >/dev/null 2>&1; then
  $apt remove -y claude-desktop
fi
rm -f /etc/apt/sources.list.d/claude-desktop.sources /etc/apt/sources.list.d/claude-desktop.list /etc/apt/keyrings/claude-desktop.asc
