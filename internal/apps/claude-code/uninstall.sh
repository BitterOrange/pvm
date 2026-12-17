if dpkg -s claude-code >/dev/null 2>&1; then
  $apt remove -y claude-code
fi
rm -f /etc/apt/sources.list.d/claude-code.sources /etc/apt/sources.list.d/claude-code.list /etc/apt/keyrings/claude-code.asc
