# native-account.ps1 PREFIX: the account this process runs as, read from its
# own token and nothing else. One line:
#
#   PREFIX account principal=AUTHORITY\USER local=True|False admin=True|False users=True|False
#
# principal and its SID come from whoami /user. local is True only when the
# authority is this machine and this machine's own account of that name has
# that very SID. admin and users are exact SID matches over every group the
# token holds, whoami listing a group kept for deny only too: an administrator
# behind a limited token still shows Administrators (S-1-5-32-544) here. The
# environment (USERNAME and the like) is never read. Evidence that cannot be
# read whole, a row without a SID among it, gives "PREFIX account incomplete"
# and exit 1: absence of a SID is never taken from a list that is not whole.
param([Parameter(Mandatory = $true)][ValidateSet('native', 'rerun')][string]$Prefix)
$ErrorActionPreference = 'Stop'
$sidForm = '^S-1-[0-9]+(-[0-9]+)+$'
function Incomplete { "$Prefix account incomplete"; exit 1 }
try {
    $u = @(whoami /user /fo csv /nh | ConvertFrom-Csv -Header Name, SID)
    if ($LASTEXITCODE -ne 0 -or $u.Count -ne 1) { Incomplete }
    $name = [string]$u[0].Name
    $sid = [string]$u[0].SID
    # The name's two parts are taken before any other match: each -match
    # replaces $Matches.
    if ($name -notmatch '^([^\\\s]+)\\([^\\\s]+)$') { Incomplete }
    $authority = $Matches[1]
    $short = $Matches[2]
    if ($sid -notmatch $sidForm) { Incomplete }
    $local = $false
    if ($authority -ieq [Environment]::MachineName) {
        $own = (New-Object System.Security.Principal.NTAccount([Environment]::MachineName, $short)).Translate([System.Security.Principal.SecurityIdentifier]).Value
        $local = ($own -eq $sid)
    }
    $g = @(whoami /groups /fo csv /nh | ConvertFrom-Csv -Header Name, Type, SID, Attributes)
    if ($LASTEXITCODE -ne 0 -or $g.Count -lt 1) { Incomplete }
    $sids = @()
    foreach ($row in $g) {
        $s = [string]$row.SID
        if ($s -notmatch $sidForm) { Incomplete }
        $sids += $s
    }
    "$Prefix account principal=$name local=$local admin=$($sids -contains 'S-1-5-32-544') users=$($sids -contains 'S-1-5-32-545')"
} catch {
    Incomplete
}
