#!/bin/sh
# Check that a branch based on main does not silently remove or revert changes inherited from main.
set -u

BASE=${GATE_BASE:-main}
git rev-parse --verify "$BASE" >/dev/null 2>&1 || {
  echo "no $BASE to compare against — nothing to check"
  exit 0
}
base=$(git rev-parse "$BASE") || exit 0
head=$(git rev-parse HEAD) || exit 1
if [ "$base" = "$head" ]; then
  echo "HEAD is $BASE: a landing check needs a landing"
  exit 0
fi

if ! git merge-base --is-ancestor "$base" HEAD; then
  echo "this branch is not on top of $BASE, so it cannot land as it is."
  echo "rebase onto $BASE and run again — this check reads what you would"
  echo "actually merge, and that is only knowable once the branch is there."
  exit 0
fi

workdir=$(mktemp -d) || exit 1
trap 'rm -rf "$workdir"' EXIT

msgs_file="$workdir/msgs"
raw_file="$workdir/raw"
raw_hex="$workdir/raw_hex"
numstat_file="$workdir/numstat"
numstat_hex="$workdir/numstat_hex"
hist_file="$workdir/hist"
hist_hex="$workdir/hist_hex"
acks_exact="$workdir/acks_exact"
acks_plain="$workdir/acks_plain"
deleted_hex="$workdir/deleted_hex"
modified_hex="$workdir/modified_hex"
gutted_hex="$workdir/gutted_hex"
reported_hex="$workdir/reported_hex"
: > "$reported_hex"

git log --format='%B' "$base..$head" > "$msgs_file" || {
  echo "no_silent_revert: failed to read commit messages for $base..$head" >&2
  exit 1
}
git diff -z -M --raw --no-abbrev "$base..$head" > "$raw_file" || {
  echo "no_silent_revert: failed to enumerate raw diff for $base..$head" >&2
  exit 1
}
git diff -z -M --numstat "$base..$head" > "$numstat_file" || {
  echo "no_silent_revert: failed to enumerate numstat diff for $base..$head" >&2
  exit 1
}

LC_ALL=C awk -v exact_out="$acks_exact" -v plain_out="$acks_plain" '
  BEGIN {
    for (i = 1; i <= 255; i++) {
      c = sprintf("%c", i)
      hex_of[c] = sprintf("%02x", i)
    }
    print "" > exact_out
    print "" > plain_out
  }
  function str_to_hex(s,    i, out) {
    out = ""
    for (i = 1; i <= length(s); i++) out = out hex_of[substr(s, i, 1)]
    return out
  }
  function is_oct(ch) { return ch ~ /^[0-7]$/ }
  # Decode a Git C-quoted body (inside outer double quotes) to exact hex.
  # Returns "" on invalid escape.
  function cquote_body_to_hex(body,    i, n, ch, nxt, d1, d2, d3, val, out) {
    n = length(body)
    out = ""
    i = 1
    while (i <= n) {
      ch = substr(body, i, 1)
      if (ch == "\\") {
        if (i == n) return ""
        nxt = substr(body, i + 1, 1)
        if (nxt == "\\")      { out = out "5c"; i += 2 }
        else if (nxt == "\"") { out = out "22"; i += 2 }
        else if (nxt == "a")  { out = out "07"; i += 2 }
        else if (nxt == "b")  { out = out "08"; i += 2 }
        else if (nxt == "f")  { out = out "0c"; i += 2 }
        else if (nxt == "n")  { out = out "0a"; i += 2 }
        else if (nxt == "r")  { out = out "0d"; i += 2 }
        else if (nxt == "t")  { out = out "09"; i += 2 }
        else if (nxt == "v")  { out = out "0b"; i += 2 }
        else if (i + 3 <= n && is_oct(nxt) && is_oct(substr(body, i + 2, 1)) && is_oct(substr(body, i + 3, 1))) {
          d1 = nxt + 0
          d2 = substr(body, i + 2, 1) + 0
          d3 = substr(body, i + 3, 1) + 0
          val = d1 * 64 + d2 * 8 + d3
          if (val <= 0 || val > 255) return ""
          out = out sprintf("%02x", val)
          i += 4
        } else {
          return ""
        }
      } else {
        out = out hex_of[ch]
        i++
      }
    }
    return out
  }
  function add_exact(h) {
    if (h != "" && !(h in seen_exact)) {
      seen_exact[h] = 1
      print h >> exact_out
    }
  }
  function add_plain_tok(tok,    h) {
    if (tok != "" && tok ~ /^[A-Za-z0-9_.\/-]+$/) {
      h = str_to_hex(tok)
      if (!(h in seen_plain)) {
        seen_plain[h] = 1
        print h >> plain_out
      }
    }
  }
  function record_prose_token(tok,    t) {
    add_plain_tok(tok)
    t = tok
    if (t ~ /[.,:;!?]$/) {
      t = substr(t, 1, length(t) - 1)
      add_plain_tok(t)
    }
    if ((substr(t, 1, 1) == "(" && substr(t, length(t), 1) == ")") ||
        (substr(t, 1, 1) == "[" && substr(t, length(t), 1) == "]")) {
      t = substr(t, 2, length(t) - 2)
      add_plain_tok(t)
      if (t ~ /[.,:;!?]$/) {
        t = substr(t, 1, length(t) - 1)
        add_plain_tok(t)
      }
    }
  }
  {
    line = $0
    sub(/\r$/, "", line)

    # Dedicated exact acknowledgement line: ack-path: "..." or ack-path: <raw>
    if (line ~ /^ack-path:[ \t]+/) {
      rest = line
      sub(/^ack-path:[ \t]+/, "", rest)
      if (length(rest) >= 2 && substr(rest, 1, 1) == "\"" && substr(rest, length(rest), 1) == "\"") {
        h = cquote_body_to_hex(substr(rest, 2, length(rest) - 2))
        if (h != "") {
          add_exact(h)
          next
        }
      } else if (rest != "") {
        add_exact(str_to_hex(rest))
        next
      }
    }

    # Scan disjoint quoted ("...") and backtick (`...`) spans; collect only
    # unquoted text for plain-token matching.
    n = length(line)
    i = 1
    unquoted = ""
    while (i <= n) {
      ch = substr(line, i, 1)
      if (ch == "\"") {
        j = i + 1
        closed = 0
        while (j <= n) {
          c2 = substr(line, j, 1)
          if (c2 == "\\") { j += 2; continue }
          if (c2 == "\"") { closed = 1; break }
          j++
        }
        if (closed) {
          h = cquote_body_to_hex(substr(line, i + 1, j - i - 1))
          if (h != "") add_exact(h)
          unquoted = unquoted " "
          i = j + 1
          continue
        }
      } else if (ch == "`") {
        j = i + 1
        closed = 0
        while (j <= n) {
          if (substr(line, j, 1) == "`") { closed = 1; break }
          j++
        }
        if (closed) {
          body = substr(line, i + 1, j - i - 1)
          if (body != "") add_exact(str_to_hex(body))
          unquoted = unquoted " "
          i = j + 1
          continue
        }
      }
      unquoted = unquoted ch
      i++
    }

    ntok = split(unquoted, toks, /[ \t]+/)
    for (k = 1; k <= ntok; k++) {
      if (toks[k] != "") record_prose_token(toks[k])
    }
  }
' "$msgs_file" || exit 1

od -An -tx1 -v "$raw_file" > "$raw_hex" || {
  echo "no_silent_revert: failed to hex-encode raw diff" >&2
  exit 1
}
LC_ALL=C awk -v del_out="$deleted_hex" -v mod_out="$modified_hex" '
  BEGIN {
    for (i = 0; i < 16; i++) hv[substr("0123456789abcdef", i + 1, 1)] = i
    n = 0; cur = ""
    printf "" > del_out
    printf "" > mod_out
  }
  function hex_to_ascii(h,    i, b, s) {
    s = ""
    for (i = 1; i <= length(h); i += 2) {
      b = hv[substr(h, i, 1)] * 16 + hv[substr(h, i + 1, 1)]
      s = s sprintf("%c", b)
    }
    return s
  }
  {
    for (i = 1; i <= NF; i++) {
      b = tolower($i)
      if (b !~ /^[0-9a-f][0-9a-f]$/) exit 2
      if (b == "00") {
        n++
        tok[n] = cur
        cur = ""
      } else {
        cur = cur b
      }
    }
  }
  END {
    if (cur != "") exit 2
    k = 1
    while (k <= n) {
      hdr = hex_to_ascii(tok[k])
      k++
      sub(/^\n/, "", hdr)
      if (substr(hdr, 1, 1) != ":") exit 2
      nf = split(hdr, f, /[ \t]+/)
      if (nf < 5 || k > n) exit 2
      oldblob = f[3]
      newblob = f[4]
      status = f[5]
      p1 = tok[k]; k++
      if (p1 == "") exit 2
      if (status ~ /^[RC]/) {
        if (k > n || tok[k] == "") exit 2
        k++
        continue
      }
      if (status == "D") {
        print p1 >> del_out
      } else if (status == "M" && oldblob != newblob && oldblob !~ /^0+$/ && newblob !~ /^0+$/) {
        print p1 " " oldblob " " newblob >> mod_out
      }
    }
  }
' "$raw_hex" || {
  echo "no_silent_revert: failed to parse NUL-delimited raw diff" >&2
  exit 1
}

od -An -tx1 -v "$numstat_file" > "$numstat_hex" || {
  echo "no_silent_revert: failed to hex-encode numstat diff" >&2
  exit 1
}
LC_ALL=C awk -v gut_out="$gutted_hex" '
  BEGIN {
    for (i = 0; i < 16; i++) hv[substr("0123456789abcdef", i + 1, 1)] = i
    n = 0; cur = ""
    printf "" > gut_out
  }
  function hex_to_ascii(h,    i, b, s) {
    s = ""
    for (i = 1; i <= length(h); i += 2) {
      b = hv[substr(h, i, 1)] * 16 + hv[substr(h, i + 1, 1)]
      s = s sprintf("%c", b)
    }
    return s
  }
  function find_tab(h, start_pos,    p) {
    for (p = start_pos; p <= length(h); p += 2) {
      if (substr(h, p, 2) == "09") return p
    }
    return 0
  }
  {
    for (i = 1; i <= NF; i++) {
      b = tolower($i)
      if (b !~ /^[0-9a-f][0-9a-f]$/) exit 2
      if (b == "00") {
        n++
        tok[n] = cur
        cur = ""
      } else {
        cur = cur b
      }
    }
  }
  END {
    if (cur != "") exit 2
    k = 1
    while (k <= n) {
      rec = tok[k]; k++
      if (rec == "") exit 2
      t1 = find_tab(rec, 1)
      if (t1 == 0) exit 2
      t2 = find_tab(rec, t1 + 2)
      if (t2 == 0) exit 2
      add_s = hex_to_ascii(substr(rec, 1, t1 - 1))
      del_s = hex_to_ascii(substr(rec, t1 + 2, t2 - t1 - 2))
      rest = substr(rec, t2 + 2)
      if (rest == "") {
        # Rename/copy: old_path\0new_path\0 follow.
        if (k + 1 > n || tok[k] == "" || tok[k + 1] == "") exit 2
        path_hex = tok[k + 1]
        k += 2
      } else {
        path_hex = rest
      }
      if (add_s == "-" && del_s == "-") continue
      if (add_s !~ /^[0-9]+$/ || del_s !~ /^[0-9]+$/) exit 2
      add = add_s + 0
      del = del_s + 0
      if (del >= 20 && add <= int(del / 10)) {
        print path_hex " " del " " add >> gut_out
      }
    }
  }
' "$numstat_hex" || {
  echo "no_silent_revert: failed to parse NUL-delimited numstat diff" >&2
  exit 1
}

is_plain_hex() {
  LC_ALL=C awk -v h="$1" '
    BEGIN {
      for (i = 0; i < 16; i++) hv[substr("0123456789abcdef", i + 1, 1)] = i
      if (length(h) == 0 || length(h) % 2 != 0) exit 1
      for (i = 1; i <= length(h); i += 2) {
        b = hv[substr(h, i, 1)] * 16 + hv[substr(h, i + 1, 1)]
        ch = sprintf("%c", b)
        if (ch !~ /^[A-Za-z0-9_.\/-]$/) exit 1
      }
      exit 0
    }
  '
}

format_hex_path() {
  LC_ALL=C awk -v h="$1" '
    BEGIN {
      for (i = 0; i < 16; i++) hv[substr("0123456789abcdef", i + 1, 1)] = i
      plain = 1
      raw = ""
      quoted = "\""
      for (i = 1; i <= length(h); i += 2) {
        b = hv[substr(h, i, 1)] * 16 + hv[substr(h, i + 1, 1)]
        ch = sprintf("%c", b)
        if (ch !~ /^[A-Za-z0-9_.\/-]$/) plain = 0
        raw = raw ch
        if (b == 92)      quoted = quoted "\\\\"
        else if (b == 34) quoted = quoted "\\\""
        else if (b == 7)  quoted = quoted "\\a"
        else if (b == 8)  quoted = quoted "\\b"
        else if (b == 9)  quoted = quoted "\\t"
        else if (b == 10) quoted = quoted "\\n"
        else if (b == 11) quoted = quoted "\\v"
        else if (b == 12) quoted = quoted "\\f"
        else if (b == 13) quoted = quoted "\\r"
        else if (b < 32 || b >= 127) quoted = quoted sprintf("\\%03o", b)
        else quoted = quoted ch
      }
      quoted = quoted "\""
      if (plain) printf "%s", raw
      else printf "%s", quoted
    }
  '
}

hex_to_raw_x() {
  LC_ALL=C awk -v h="$1" '
    BEGIN {
      for (i = 0; i < 16; i++) hv[substr("0123456789abcdef", i + 1, 1)] = i
      for (i = 1; i <= length(h); i += 2) {
        b = hv[substr(h, i, 1)] * 16 + hv[substr(h, i + 1, 1)]
        printf "%c", b
      }
      printf "x"
    }
  '
}

acknowledged_hex() {
  h=$1
  if grep -Fxq -- "$h" "$acks_exact"; then
    return 0
  fi
  if is_plain_hex "$h" && grep -Fxq -- "$h" "$acks_plain"; then
    return 0
  fi
  return 1
}

bad=0

# 1. Removed outright (-M keeps renames out of D).
while IFS= read -r ph; do
  [ -n "$ph" ] || continue
  printf '%s\n' "$ph" >> "$reported_hex"
  acknowledged_hex "$ph" && continue
  disp=$(format_hex_path "$ph")
  printf 'REMOVED WITHOUT SAYING SO: %s\n' "$disp"
  bad=1
done < "$deleted_hex"

# 2. Gutted: a lot taken out, almost nothing put back.
while IFS=' ' read -r ph del add; do
  [ -n "$ph" ] || continue
  if grep -Fxq -- "$ph" "$reported_hex"; then
    continue
  fi
  printf '%s\n' "$ph" >> "$reported_hex"
  acknowledged_hex "$ph" && continue
  disp=$(format_hex_path "$ph")
  printf 'GUTTED WITHOUT SAYING SO: %s (-%s +%s)\n' "$disp" "$del" "$add"
  bad=1
done < "$gutted_hex"

# 3. Exact whole-file restoration: a modified file whose blob at HEAD matches
# an earlier blob of the exact same path in $BASE's history (including
# equal-size restorations). Uses NUL-delimited git log --raw with literal
# pathspec; never skips failed lookups.
while IFS=' ' read -r ph base_blob head_blob; do
  [ -n "$ph" ] || continue
  if grep -Fxq -- "$ph" "$reported_hex"; then
    continue
  fi
  raw_x=$(hex_to_raw_x "$ph") || exit 1
  raw_path=${raw_x%x}
  git log -z --format='COMMIT %H' --raw --no-abbrev "$base" -- ":(literal)$raw_path" > "$hist_file" || {
    printf 'no_silent_revert: failed to read history for %s\n' "$(format_hex_path "$ph")" >&2
    exit 1
  }
  od -An -tx1 -v "$hist_file" > "$hist_hex" || {
    printf 'no_silent_revert: failed to hex-encode history for %s\n' "$(format_hex_path "$ph")" >&2
    exit 1
  }
  match=$(LC_ALL=C awk -v want_path="$ph" -v want_blob="$head_blob" '
    BEGIN {
      for (i = 0; i < 16; i++) hv[substr("0123456789abcdef", i + 1, 1)] = i
      n = 0; cur = ""
    }
    function hex_to_ascii(h,    i, b, s) {
      s = ""
      for (i = 1; i <= length(h); i += 2) {
        b = hv[substr(h, i, 1)] * 16 + hv[substr(h, i + 1, 1)]
        s = s sprintf("%c", b)
      }
      return s
    }
    {
      for (i = 1; i <= NF; i++) {
        b = tolower($i)
        if (b !~ /^[0-9a-f][0-9a-f]$/) exit 2
        if (b == "00") {
          n++
          tok[n] = cur
          cur = ""
        } else {
          cur = cur b
        }
      }
    }
    END {
      if (cur != "") exit 2
      commit = ""; fallback = ""; printed = 0
      k = 1
      while (k <= n) {
        txt = hex_to_ascii(tok[k]); k++
        sub(/^\n/, "", txt)
        if (substr(txt, 1, 7) == "COMMIT ") {
          commit = substr(txt, 8)
          if (commit == "") exit 2
          continue
        }
        if (substr(txt, 1, 1) == ":") {
          if (commit == "") exit 2
          nf = split(txt, f, /[ \t]+/)
          if (nf < 5 || k > n) exit 2
          ob = f[3]; nb = f[4]; st = f[5]
          p = tok[k]; k++
          if (p == "") exit 2
          if (st ~ /^[RC]/) {
            if (k > n || tok[k] == "") exit 2
            p = tok[k]; k++
          }
          if (p == want_path) {
            if (nb == want_blob) { printed = 1; print commit; exit 0 }
            if (fallback == "" && ob == want_blob && ob !~ /^0+$/) fallback = commit "^"
          }
          continue
        }
        exit 2
      }
      if (!printed && fallback != "") print fallback
    }
  ' "$hist_hex") || {
    printf 'no_silent_revert: failed to parse history for %s\n' "$(format_hex_path "$ph")" >&2
    exit 1
  }
  [ -n "$match" ] || continue
  printf '%s\n' "$ph" >> "$reported_hex"
  acknowledged_hex "$ph" && continue
  disp=$(format_hex_path "$ph")
  printf 'EXACT WHOLE-FILE RESTORATION WITHOUT SAYING SO: %s (blob matches %s)\n' "$disp" "$match"
  bad=1
done < "$modified_hex"

if [ "$bad" != 0 ]; then
  cat <<'WHY'

A landing removed, gutted, or restored work to an earlier version without
naming its exact path. Two things this is, and they are told apart by
looking, not by guessing:

  * You meant it. Say so in the commit message — name the exact
    repository-relative path (plain paths [A-Za-z0-9_./-]+ in prose, or
    for any path including spaces/special characters, exact double-quoted
    "...", backticked `...`, or a dedicated `ack-path: "..."` line matching
    the path shown above), and this check is satisfied.

  * You did not mean it. Then your worktree holds an older copy of
    someone else's file and `git add -A` staged its absence or earlier
    contents. Check with `git show --stat HEAD`: a file you never opened
    appearing in your own stat is the whole signal. `git rebase main` and
    re-stage by path, or `git checkout main -- <path>` for the ones you
    did not touch.

WHY
  exit 1
fi
echo "this landing removes nothing it did not write about"
