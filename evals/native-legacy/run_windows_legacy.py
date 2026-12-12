"""Execute the frozen legacy checks on an isolated Windows runner and index each source assertion."""
import argparse
import hashlib
import json
import locale
import os
import pathlib
import re
import shutil
import socket
import subprocess
import time

import current_session_replay
from run_m8_backfill import run as verify_m8

HERE=pathlib.Path(__file__).resolve().parent
SOURCE_REVISION="940cddc41561233efe7b90f231c4607f0669ce9b"
LINE=re.compile(r"^\[(PASS|FAIL|SKIP)\]\s+(.*)$")


def save(path,value):
    path.write_text(json.dumps(value,ensure_ascii=False,indent=2)+"\n",encoding="utf-8")


def report_conditions(file, definitions, events):
    grouped={}
    for event in events:
        grouped.setdefault(event["name"],[]).append(event)
    entries=[]
    for spec in definitions:
        row={"source":file,"sourceLine":spec["line"],"assertion":spec["name"],"sourceLink":spec["link"]}
        recorded=grouped.get(spec["name"],[])
        if file.endswith("reply-persist.ps1") and spec["name"].startswith("replyTo.") and sum(a["name"]==spec["name"] for a in definitions)>1:
            # The else branch hardcodes a failure when the snapshot is absent. Distinguish
            # successful live-snapshot checks from an unexecuted diagnostic path.
            fail_branch=spec["condition"].startswith("$false ")
            recorded=[e for e in recorded if (e["observed"].strip()=="no snapshot")==fail_branch]
        row["events"]=recorded
        if not recorded:
            row["result"]="not-observed"
        elif any(e["status"]=="FAIL" for e in recorded):
            row["result"]="failed"
        elif any(e["status"]=="SKIP" for e in recorded):
            row["result"]="script-explicit-skip"
        else:
            row["result"]="passed"
        entries.append(row)
    return entries


def parse_events(text, code, definitions):
    names = sorted({item["name"] for item in definitions}, key=len, reverse=True)
    events = []
    for lineno, line in enumerate(text.splitlines(), 1):
        match = LINE.match(line.strip())
        if not match:
            continue
        body = match[2]
        for name in names:
            if body.startswith(name + ":"):
                events.append({"status": match[1], "name": name, "observed": body[len(name)+1:].strip(),
                               "logLine": lineno, "log": f"{code}/stdout.log"})
                break
        else:
            events.append({"status": match[1], "name": None, "observed": body,
                           "logLine": lineno, "log": f"{code}/stdout.log"})
    return events


def qualify_conditions(stem, details):
    """Retain all 125 source lines and distinguish actual missing work from alternatives."""
    results = {row["sourceLine"]: row["result"] for row in details["conditions"]}
    snapshot_fields = {141:135, 142:136, 143:137, 144:138, 145:139}
    alternative_terminal = {134:145, 145:134}
    conditional = []
    boundary = []
    incomplete = []
    for line, status in results.items():
        if status in ("passed", "passed-equivalent", "failed", "failed-equivalent"):
            continue
        if status == "not-observed" and stem == "reply-persist" and line in snapshot_fields and results.get(snapshot_fields[line]) in ("passed","failed"):
            conditional.append({"line":line,"reason":"missing-snapshot diagnostic was not entered; same field was checked on the real snapshot"})
        elif status == "not-observed" and stem == "workflow-restart" and line in alternative_terminal and results.get(alternative_terminal[line]) in ("passed","failed"):
            conditional.append({"line":line,"reason":"the other terminal-state branch actually ran; see its recorded outcome"})
        elif status == "not-observed" and stem == "category-backfill" and line in (95,106) and details["status"]=="historical-process-unavailable":
            boundary.append({"line":line,"reason":"verified pre-M14 executable unavailable; historical process and live write not replayed"})
        else:
            incomplete.append({"line":line,"status":status})
    return {"conditionalNotEntered":conditional,"unverifiedHistoricalProcess":boundary,"unverifiedRequired":incomplete}


def launch_script(exe,repo,destination,port,script,old,definitions):
    destination.mkdir()
    tmp=destination/"temp"
    tmp.mkdir()
    code=script.stem
    shell = shutil.which("pwsh.exe")
    if not shell:
        raise OSError("PowerShell 7 (pwsh.exe) required for the original UTF-8 scripts")
    args=[shell,"-NoProfile","-NonInteractive","-File",str(script)]
    if code=="category-backfill":
        args.extend(["-NewExe",str(exe),"-OldExe",str(old)])
    else:
        args.extend(["-Exe",str(exe)])
    args.extend(["-Port",str(port)])
    if code=="runtime-recovery":
        args.append("-StrictResume")
    if code in current_session_replay.SIGNED_HASHES:
        args = [shell, "-NoProfile", "-NonInteractive", "-File", str(HERE / "session_scoped_process.ps1"),
                "-Source", str(script), "-Binary", str(exe), "-Port", str(port)]
    with socket.socket() as probe:
        probe.setsockopt(socket.SOL_SOCKET,socket.SO_EXCLUSIVEADDRUSE,1)
        probe.bind(("127.0.0.1",port))
    env={k:v for k,v in os.environ.items() if not k.startswith(("SIMO_","AGENTD_")) and k.upper() not in
         {"OPENAI_API_KEY","DEEPSEEK_API_KEY","ANTHROPIC_API_KEY","HTTP_PROXY","HTTPS_PROXY","ALL_PROXY"}}
    env.update(TMP=str(tmp),TEMP=str(tmp),SIMO_HOME=str(tmp/"isolated-default"),AGENTD_HOME=str(tmp/"isolated-default"),
               SIMO_LLM="mock",SIMO_MODEL="mock",AGENTD_LLM="mock",NO_PROXY="127.0.0.1,localhost,::1")
    log=destination/"stdout.log"
    with log.open("wb") as stdout, (destination/"stderr.log").open("wb") as stderr:
        process=subprocess.Popen(args,cwd=repo,env=env,stdout=stdout,stderr=stderr)
        try:
            exitcode=process.wait(timeout=540)
        except subprocess.TimeoutExpired:
            subprocess.run(["taskkill","/PID",str(process.pid),"/T","/F"],capture_output=True,check=False)
            exitcode=process.wait(timeout=12)
            exitcode=exitcode or 124
    data=log.read_bytes()
    if data[:2] in (b"\xff\xfe",b"\xfe\xff"):
        text=data.decode("utf-16")
    else:
        try: text=data.decode("utf-8-sig")
        except UnicodeDecodeError: text=data.decode(locale.getpreferredencoding(False),"replace")
    return exitcode,parse_events(text,code,definitions)



def current_session_attempt(exe, out, file, original, definitions, port, plan):
    stem = pathlib.Path(file).stem
    root = out / "current-session-source"
    script = root / file
    script.parent.mkdir(parents=True, exist_ok=True)
    adapted, mapping = current_session_replay.prepare(stem, original)
    script.write_bytes(adapted)
    attempt = {"script": str(script.relative_to(out).as_posix()),
               "originalSHA256": hashlib.sha256(original).hexdigest(),
               "replaySHA256": hashlib.sha256(adapted).hexdigest(),
               "lineMap": mapping, "port": port, "status": "plan"}
    if plan:
        return attempt
    folder = out / "current-session" / stem
    folder.parent.mkdir(parents=True, exist_ok=True)
    exitcode, events = launch_script(exe, root, folder, port, script, None, definitions)
    for event in events:
        event["log"] = "current-session/" + event["log"]
    checks = report_conditions(file, definitions, events)
    records, valid = current_session_replay.identities(stem, (folder / "stdout.log").read_text(encoding="utf-8-sig", errors="replace"))
    complete = exitcode == 0 and valid and len(checks) == len(mapping) and all(
        c["result"] == "passed" and len(c["events"]) == 1 for c in checks)
    attempt.update(status="passed" if complete else "failed", exitCode=exitcode,
                   identities=records, identityChecksPassed=valid, conditions=checks,
                   stdout=str((folder/"stdout.log").relative_to(out).as_posix()),
                   stderr=str((folder/"stderr.log").relative_to(out).as_posix()))
    return attempt



def main():
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("--repo",type=pathlib.Path,required=True)
    p.add_argument("--manifest",type=pathlib.Path,required=True)
    p.add_argument("--out",type=pathlib.Path,required=True)
    p.add_argument("--exe",type=pathlib.Path,help="Use when the build manifest's binary path is on a different host")
    p.add_argument("--first-port",type=int,default=46120)
    p.add_argument("--case",action="append",help="Selected script stem. Default all 12.")
    p.add_argument("--old-exe",type=pathlib.Path)
    p.add_argument("--old-sha256")
    p.add_argument("--old-source",help="Verified provenance for the exact pre-M14 executable")
    p.add_argument("--plan",action="store_true",help="Validate the manifest, scripts, and matrix on any OS without starting services")
    args=p.parse_args()
    repo=args.repo.resolve();out=args.out.resolve()
    manifest=json.loads(args.manifest.read_text(encoding="utf-8-sig"))
    if bool(args.old_exe)!=bool(args.old_sha256) or bool(args.old_exe)!=bool(args.old_source):
        p.error("--old-exe, --old-sha256 and --old-source must be supplied together")
    old=None
    if args.old_exe:
        old=args.old_exe.resolve()
        if hashlib.sha256(old.read_bytes()).hexdigest()!=args.old_sha256.lower():p.error("pre-M14 executable checksum mismatch")
    exe=pathlib.Path(args.exe or manifest.get("binary") or manifest["executable"]).resolve()
    binary_sha=hashlib.sha256(exe.read_bytes()).hexdigest()
    if binary_sha!=(manifest.get("sha256") or manifest["binarySHA256"]):p.error("candidate binary checksum mismatch")
    revision=manifest["sourceHead"]
    if subprocess.check_output(["git","-C",str(repo),"rev-parse",revision],text=True).strip()!=revision:p.error("candidate revision unavailable")
    if manifest.get("sourceStatus") != "" and not args.plan:p.error("official legacy eligibility requires the candidate's clean build manifest")
    if os.name!="nt" and not args.plan:p.error("the original PowerShell scripts require Windows")
    inventory=json.loads((HERE/"旧评估逐断言.json").read_text(encoding="utf-8"))["files"]
    wanted=set(args.case or [pathlib.Path(f).stem for f in inventory])
    if not wanted.issubset({pathlib.Path(f).stem for f in inventory}):p.error("unknown script")
    if not 1024<=args.first_port<=65536-2*len(inventory) or any(args.first_port<=n<args.first_port+2*len(inventory) for n in (8787,)):p.error("choose unoccupied high ports outside the deployment")
    out.mkdir(parents=True,exist_ok=False)
    src=out/"legacy-source"
    (src/"evals").mkdir(parents=True)
    result={"legacyRevision":SOURCE_REVISION,"candidateRevision":revision,"candidateBinarySHA256":binary_sha,
            "optionalOldProvenance":args.old_source,"optionalOldSHA256":args.old_sha256,"startedAt":time.time(),"plan":args.plan,"scripts":{}}
    for index,(file,entry) in enumerate(inventory.items()):
        stem=pathlib.Path(file).stem
        if stem not in wanted:continue
        data=subprocess.check_output(["git","-C",str(repo),"show",SOURCE_REVISION+":"+file])
        script=src/file;script.write_bytes(data)
        details={"source":file,"sha256":hashlib.sha256(data).hexdigest(),"port":args.first_port+index,"cases":entry["cases"],"events":[],"conditions":[]}
        result["scripts"][stem]=details
        if args.plan:
            details["status"]="plan";details["conditions"]=report_conditions(file,entry["assertions"],[])
        elif stem=="category-backfill" and old is None:
            try:
                modern=verify_m8(repo,args.manifest,out/"category-m8-equivalent",args.first_port+index,exe)
                details["status"]="historical-process-unavailable"
                details["currentMigrationResult"]=modern
                for definition in entry["assertions"]:
                    matched=[x for x in modern["checks"] if x["legacyLine"]==definition["line"]]
                    details["conditions"].append({"source":file,"sourceLine":definition["line"],"assertion":definition["name"],
                        "result":("passed-equivalent" if matched and matched[0]["result"]=="passed" else "failed-equivalent" if matched else "not-observed"),
                        "method":"真实历史数据库升级，旧进程未启动","evidence":"category-m8-equivalent/result.json","observed":matched})
            except Exception as exc:
                details.update(status="harness-failure",error=f"{type(exc).__name__}: {exc}",
                               conditions=report_conditions(file,entry["assertions"],[]))

        else:
            try:
                exitcode,events=launch_script(exe,src,out/stem,args.first_port+index,script,old,entry["assertions"])
                details.update(exitCode=exitcode,events=events,status="executed" if exitcode==0 and events else "failed")
                details["conditions"]=report_conditions(file,entry["assertions"],events)
            except (OSError,subprocess.SubprocessError) as exc:
                details.update(status="harness-failure",error=str(exc),conditions=report_conditions(file,entry["assertions"],[]))
        if stem in current_session_replay.SIGNED_HASHES:
            try:
                replay = current_session_attempt(exe, out, file, data, entry["assertions"],
                                                 args.first_port + len(inventory) + index, args.plan)
                details["currentSessionReplay"] = replay
                if not args.plan:
                    stderr_path = out / stem / "stderr.log"
                    stderr = stderr_path.read_text(encoding="utf-8-sig", errors="replace") if stderr_path.exists() else ""
                    details["expectedHistoricalPrerequisite"] = current_session_replay.expected_original_boundary(stem, details, stderr)
            except (OSError, ValueError, subprocess.SubprocessError) as exc:
                details["currentSessionReplay"] = {"status": "harness-failure", "error": str(exc)}
        save(out/"matrix.json",result)
    for name, details in result["scripts"].items():
        if not args.plan:
            details.update(qualify_conditions(name,details))
        replay = details.get("currentSessionReplay", {})
        if not args.plan and details.get("expectedHistoricalPrerequisite") and replay.get("status") == "passed":
            missing = details["unverifiedRequired"]
            replayed = {row["sourceLine"] for row in replay["conditions"] if row["result"] == "passed"}
            details["currentSessionQualifiedLines"] = [row["line"] for row in missing if row["line"] in replayed]
            details["originalUnverifiedRequired"] = missing
            details["unverifiedRequired"] = [row for row in missing if row["line"] not in replayed]
    result["finishedAt"]=time.time()
    result["missingOrSkipped"]=[{"script":k,"sourceLine":e["sourceLine"],"result":e["result"]} for k,d in result["scripts"].items() for e in d["conditions"] if e["result"] not in ("passed","passed-equivalent")]
    result["originalAttemptsFailed"] = [name for name, d in result["scripts"].items() if d["status"] in ("failed", "harness-failure")]
    result["actualFailures"] = []
    for name, d in result["scripts"].items():
        replay = d.get("currentSessionReplay", {})
        recognised = bool(d.get("expectedHistoricalPrerequisite") and replay.get("status") == "passed"
                          and d.get("currentSessionQualifiedLines") and not d["unverifiedRequired"])
        if ((name in result["originalAttemptsFailed"] and not recognised)
            or replay.get("status") in ("failed", "harness-failure")
            or any(e["result"] in ("failed", "failed-equivalent") for e in d["conditions"])
            or (d.get("currentMigrationResult") or {}).get("pass") is False):
            result["actualFailures"].append(name)
    result["unverifiedRequired"] = [{"script":name,**row} for name,details in result["scripts"].items() for row in details.get("unverifiedRequired",[])]
    result["unverifiedHistoricalProcess"] = [{"script":name,**row} for name,details in result["scripts"].items() for row in details.get("unverifiedHistoricalProcess",[])]
    result["fullyVerified"] = not args.plan and not (result["actualFailures"] or result["unverifiedRequired"] or result["unverifiedHistoricalProcess"])
    save(out/"matrix.json",result)
    print(json.dumps({"output":str(out/"matrix.json"),"scripts":len(result["scripts"]),"plan":args.plan,"missingOrSkipped":len(result["missingOrSkipped"]),"actualFailures":result["actualFailures"]}))
    # Branches not taken, original SKIPs, and the unavailable pre-M14 process remain visible
    # in the matrix. QA signs those separately under the original qualification rules.
    return bool(result["actualFailures"] or result["unverifiedRequired"])


if __name__=="__main__":
    raise SystemExit(main())
