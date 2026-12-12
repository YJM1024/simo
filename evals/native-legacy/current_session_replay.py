"""Re-run two retired session prerequisites while preserving the signed PS assertions."""

import hashlib
import json
import re

M27 = "m27-m30-env"
TEAM = "team-v1-persist"
SIGNED_HASHES = {
    M27: "54e1dd06df8add323d9ba286b67944b08a2ef7557fd3f4d21032055d3a74ea1d",
    TEAM: "5620c523408b0bb28ac6df6bee0f2ae25343e3b4a504408935ffdd543d4ca633",
}
BEFORE_LINES = {M27: {62}, TEAM: {76, 87, 92, 101}}
BLOCK_CODE = {M27: "session_not_found", TEAM: "TEAM_ACCESS_DENIED"}
MARKER = "[CURRENT-SESSION] "

CREATE_SESSION = """$createBody = @{parentId='main'; title="envoff-$tag"; draft=$false} | ConvertTo-Json -Compress
$created = Invoke-WebRequest ($base + '/api/sessions') -Method Post -Body $createBody -ContentType 'application/json' -UseBasicParsing
$session = ($created.Content | ConvertFrom-Json).session
$sid = [string]$session.id
if ([int]$created.StatusCode -ne 201 -or -not $sid -or $sid -eq 'main' -or $session.parentId -ne 'main') {
  throw 'Creating the required durable child session did not return its ID and parent'
}
Write-Host ('[CURRENT-SESSION] ' + (@{action='create-session';status=201;sessionId=$sid;parentId=$session.parentId;source='POST /api/sessions'} | ConvertTo-Json -Compress))"""

READ_MESSAGES = """$messagePath = '/api/teams/' + [uri]::EscapeDataString($teamId) + '/messages'
$denied = Invoke-WebRequest ($base + $messagePath) -SkipHttpErrorCheck -UseBasicParsing
$errorBody = $denied.Content | ConvertFrom-Json
if ([int]$denied.StatusCode -ne 403 -or $errorBody.code -ne 'TEAM_ACCESS_DENIED' -or
    $null -ne $errorBody.messages -or $denied.Content.Contains($content)) {
  throw 'Private team messages did not reject a request without session scope'
}
$readerSession = READER
if (-not $readerSession -or $readerSession -eq 'main') { throw 'Missing team member session' }
$allowed = Invoke-WebRequest ($base + $messagePath + '?sessionId=' + [uri]::EscapeDataString($readerSession)) -UseBasicParsing
if ([int]$allowed.StatusCode -ne 200) { throw 'Team member could not read its messages' }
VARIABLE = $allowed.Content | ConvertFrom-Json
if (-not $sent.data.id -or @((VARIABLE).messages | Where-Object { $_.id -eq $sent.data.id -and $_.payload.content -eq $content }).Count -ne 1) {
  throw 'Member did not read the exact message returned by team.message.send'
}
Write-Host ('[CURRENT-SESSION] ' + (@{action='private-team-read';phase='PHASE';teamId=$teamId;sessionId=$readerSession;memberRole='ROLE';source='team.create.data.members';sentMessageId=$sent.data.id;readStatus=200;unscopedStatus=403;unscopedCode=$errorBody.code} | ConvertTo-Json -Compress))"""


def prepare(stem, data):
    digest = hashlib.sha256(data).hexdigest()
    if digest != SIGNED_HASHES[stem]:
        raise ValueError(f"{stem}: historical source fingerprint mismatch: {digest}")
    text = data.decode("utf-8")
    if stem == M27:
        substitutions = [('$sid = "envoff-$tag"', CREATE_SESSION)]
    else:
        substitutions = []
        for variable, reader, phase, role in [
            ("$msgsBefore", "$fromSession", "before-restart", "sender"),
            ("$msgsAfter", "$toSession", "after-restart", "recipient"),
        ]:
            original = variable + " = Get-Json ('/api/teams/' + $teamId + '/messages')"
            replacement = READ_MESSAGES.replace("VARIABLE", variable).replace("READER", reader)
            substitutions.append((original, replacement.replace("PHASE", phase).replace("ROLE", role)))
    generated = text
    for original, replacement in substitutions:
        if generated.splitlines().count(original) != 1:
            raise ValueError(f"{stem}: expected one exact prerequisite line: {original}")
        generated = generated.replace(original, replacement)
    old = [(i, line) for i, line in enumerate(text.splitlines(), 1) if line.startswith("Add-Check ")]
    new = [(i, line) for i, line in enumerate(generated.splitlines(), 1) if line.startswith("Add-Check ")]
    if len(old) != 12 or [line for _, line in old] != [line for _, line in new]:
        raise ValueError(f"{stem}: original acceptance expressions changed")
    return generated.encode("utf-8"), [{"sourceLine": before, "replayLine": after}
                                      for (before, _), (after, _) in zip(old, new)]


def identities(stem, output):
    records = []
    for line in output.splitlines():
        if line.startswith(MARKER):
            records.append(json.loads(line[len(MARKER):]))
    if stem == M27:
        return records, (len(records) == 1 and records[0].get("action") == "create-session"
                         and records[0].get("status") == 201 and records[0].get("parentId") == "main"
                         and bool(records[0].get("sessionId")) and records[0]["sessionId"] != "main")
    if len(records) != 2:
        return records, False
    before, after = records
    valid = all(r.get("action") == "private-team-read" and r.get("source") == "team.create.data.members"
                and r.get("readStatus") == 200 and r.get("unscopedStatus") == 403
                and r.get("unscopedCode") == "TEAM_ACCESS_DENIED" and r.get("sessionId")
                and r.get("sentMessageId") and r.get("teamId") for r in records)
    return records, bool(valid and before.get("phase") == "before-restart" and after.get("phase") == "after-restart"
                         and before.get("memberRole") == "sender" and after.get("memberRole") == "recipient"
                         and before["teamId"] == after["teamId"] and before["sentMessageId"] == after["sentMessageId"]
                         and before["sessionId"] != after["sessionId"])


def expected_original_boundary(stem, detail, stderr):
    if detail.get("status") != "failed" or not detail.get("exitCode") or len(detail["conditions"]) != 12:
        return False
    expected = BEFORE_LINES[stem]
    seen = {r["sourceLine"] for r in detail["conditions"] if r["result"] == "passed"}
    if seen != expected or any(row["result"] != "not-observed" for row in detail["conditions"]
                               if row["sourceLine"] not in expected):
        return False
    clean = re.sub(r"\x1b\[[0-9;]*m", "", stderr)
    return bool(re.search(r'"code"\s*:\s*"' + BLOCK_CODE[stem] + r'"', clean))
