# Sourced by the packaging scripts after `cd "$root"` and the VERSION check:
#   . packaging/vcs-mode.sh
#   aii_prepare_vcs "$root"
#
# Resolves Go's -buildvcs mode strictly from the tree rooted at "$1" and clears
# inherited Git repository overrides for the entire select/build/check sequence
# so neither git nor Go's own VCS stamping can read a different repository:
#   - No .git entry at "$1": AII_VCS_STATE=none, AII_BUILDVCS=-buildvcs=false
#     (a VCS-less copy never walks into an ancestor .git such as /tmp/.git).
#   - Valid git worktree rooted at "$1" (normal .git dir or linked worktree
#     .git file, with GIT_CEILING_DIRECTORIES blocking ancestor discovery):
#     AII_VCS_STATE=repo, AII_BUILDVCS=-buildvcs=true (explicit CLI flag
#     overrides caller GOFLAGS=-buildvcs=false).
#   - Present-but-invalid .git entry at "$1" (empty dir, malformed gitfile,
#     dangling symlink, dubious ownership, or bare/corrupt repo): refuses
#     closed with exit 1 even when a valid ancestor git repository exists.
aii_prepare_vcs() {
  _vcs_root="$1"
  unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_OBJECT_DIRECTORY \
        GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR GIT_CEILING_DIRECTORIES

  _vcs_real=$(cd "$_vcs_root" 2>/dev/null && pwd -P) || {
    echo "vcs-mode: cannot resolve build root '$_vcs_root'" >&2
    exit 1
  }

  if [ ! -e "$_vcs_real/.git" ] && [ ! -L "$_vcs_real/.git" ]; then
    AII_VCS_STATE=none
    AII_BUILDVCS=-buildvcs=false
    return 0
  fi

  _vcs_parent=$(dirname "$_vcs_real")
  _vcs_top=$(GIT_CEILING_DIRECTORIES="$_vcs_parent" git -C "$_vcs_real" rev-parse --show-toplevel 2>&1) || {
    _vcs_rc=$?
    echo "vcs-mode: invalid git checkout at $_vcs_real/.git (git exit $_vcs_rc): $_vcs_top" >&2
    exit 1
  }
  _vcs_top_real=$(cd "$_vcs_top" 2>/dev/null && pwd -P) || {
    echo "vcs-mode: cannot resolve git toplevel '$_vcs_top' for $_vcs_real/.git" >&2
    exit 1
  }
  if [ "$_vcs_top_real" != "$_vcs_real" ]; then
    echo "vcs-mode: $_vcs_real/.git resolved to $_vcs_top_real, not $_vcs_real" >&2
    exit 1
  fi
  _vcs_inside=$(GIT_CEILING_DIRECTORIES="$_vcs_parent" git -C "$_vcs_real" rev-parse --is-inside-work-tree 2>&1) || {
    _vcs_rc=$?
    echo "vcs-mode: $_vcs_real/.git is not a usable worktree (git exit $_vcs_rc): $_vcs_inside" >&2
    exit 1
  }
  if [ "$_vcs_inside" != "true" ]; then
    echo "vcs-mode: $_vcs_real/.git is not a git worktree (is-inside-work-tree=$_vcs_inside)" >&2
    exit 1
  fi

  AII_VCS_STATE=repo
  AII_BUILDVCS=-buildvcs=true
}
