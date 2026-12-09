package test

const browserscopeStandIn = `case " $* " in
  *" ./test/browserscope "*)
    bs_run=; bs_out=; bs_pkg=-; bs_role=finder; bs_prev=
    for bs_a in "$@"; do
      case "$bs_prev" in -run) bs_run=$bs_a ;; -out) bs_out=$bs_a ;; -list) bs_role=browser ;; esac
      case "$bs_a" in ./internal/*) bs_pkg=$bs_a ;; esac
      bs_prev=$bs_a
    done
    [ -n "$bs_run" ] && [ -n "$bs_out" ] || { echo "browserscope stand-in: no -run or -out" >&2; exit 1; }
    printf '# end %s %s %s 0 e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855\n' "$bs_run" "$bs_pkg" "$bs_role" > "$bs_out"
    bs_sum=$( (sha256sum < "$bs_out" 2>/dev/null || shasum -a 256 < "$bs_out") | cut -d' ' -f1)
    printf '%s %s\n' "$bs_out" "$bs_sum"
    exit 0 ;;
esac
`
