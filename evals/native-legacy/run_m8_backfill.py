"""Verify migration v10 using the archived M8 SQLite input and a pinned product binary."""
import argparse
import hashlib
import json
import os
import pathlib
import socket
import sqlite3
import subprocess
import time
import urllib.request

REVISION = "08a47ca596795bca94648900c926fe2aa7bc6d6f"
HERE = pathlib.Path(__file__).resolve().parent
OPEN = urllib.request.build_opener(urllib.request.ProxyHandler({})).open


def digest(data):
    return hashlib.sha256(data).hexdigest()


def run(repo, manifest, out, port=0, binary=None):
    manifest = json.loads(pathlib.Path(manifest).read_text(encoding="utf-8-sig"))
    if manifest.get("sourceStatus") != "":
        raise ValueError("candidate manifest must identify a clean source tree")
    exe = pathlib.Path(binary or manifest.get("binary") or manifest["executable"]).resolve()
    binary_sha = digest(exe.read_bytes())
    if binary_sha != (manifest.get("sha256") or manifest["binarySHA256"]):
        raise ValueError("candidate binary checksum differs from the supplied manifest")
    out.mkdir(parents=True, exist_ok=False)
    home = out / "home"
    home.mkdir()
    pinned = json.loads((HERE / "真实M8迁移输入.json").read_text(encoding="utf-8"))
    if pinned["revision"] != REVISION:
        raise ValueError("unexpected historical fixture revision")
    for old, known in pinned["files"].items():
        blob = subprocess.check_output(["git", "-C", str(repo), "show", REVISION + ":.m8-eval-home/" + old])
        if digest(blob) != known["sha256"]:
            raise ValueError(f"historical input checksum drift in {old}")
        (home / old.replace("agentd", "simo")).write_bytes(blob)
    def db_read():
        return sqlite3.connect((home / "simo.db").as_uri() + "?mode=ro", uri=True)
    db = db_read()
    try:
        before = {i:(session, role, digest(text.encode())) for i,session,role,text in
                  db.execute("SELECT id,session_id,role,text FROM messages")}
        version = db.execute("SELECT max(version) FROM schema_migrations WHERE module='chat'").fetchone()[0]
        if version != 4 or len(before) != 96 or "category" in [r[1] for r in db.execute("pragma table_info(messages)")]:
            raise AssertionError("unexpected old message schema or record count")
    finally:
        db.close()
    probe = socket.socket()
    try:
        if os.name == "nt":
            probe.setsockopt(socket.SOL_SOCKET, socket.SO_EXCLUSIVEADDRUSE, 1)
        probe.bind(("127.0.0.1",port))
        port = probe.getsockname()[1]
    finally:
        probe.close()
    env = {k:v for k,v in os.environ.items() if not k.startswith(("SIMO_","AGENTD_")) and k not in
           {"OPENAI_API_KEY","DEEPSEEK_API_KEY","ANTHROPIC_API_KEY","HTTP_PROXY","HTTPS_PROXY","ALL_PROXY"}}
    env.update(SIMO_HOME=str(home), SIMO_MODEL="mock", SIMO_LLM="mock", AGENTD_HOME=str(home), AGENTD_LLM="mock")
    def read(path):
        with OPEN(f"http://127.0.0.1:{port}"+path, timeout=2) as response:
            return json.load(response)
    checks=[]
    def check(line, ok, observed):
        checks.append({"legacyLine":line,"result":"passed" if ok else "failed","observed":observed})
        if not ok:
            raise AssertionError(f"legacy line {line}, observed {observed}")
    result={"candidateRevision":manifest["sourceHead"],"binarySHA256":binary_sha,"historicalRevision":REVISION,"port":port,
            "method":"Real historical SQLite + WAL, copied under isolated SIMO_HOME; current binary starts on it. Historical executable not run.",
            "historicalProcessClauses":{"95":"no historical executable in available revision history",
                "106":"96 archived original rows retained, historical process not run again"},"checks":checks}
    server=None
    try:
        check(120, (home/"simo.db").is_file(),{"oldChatVersion":version,"messages":len(before)})
        with (out/"server.log").open("wb") as log:
            server=subprocess.Popen([str(exe),"serve","-addr",f"127.0.0.1:{port}","-model","mock"],cwd=out,
                                    stdout=log,stderr=subprocess.STDOUT,env=env)
            deadline=time.monotonic()+24
            while time.monotonic()<deadline:
                if server.poll() is not None:
                    raise RuntimeError("candidate exited during migration")
                try:
                    if read("/api/health"):
                        break
                except OSError:
                    time.sleep(.1)
            else:
                raise RuntimeError("candidate health never became ready")
            db=db_read()
            try:
                newver=db.execute("SELECT max(version) FROM schema_migrations WHERE module='chat'").fetchone()[0]
                after={i:(s,r,digest(t.encode()),c) for i,s,r,t,c in db.execute(
                    "SELECT id,session_id,role,text,category FROM messages") if i in before}
            finally:
                db.close()
            check(125,newver>=10,{"serverPID":server.pid,"newChatVersion":newver})
            rows=read("/api/sessions/main/messages?scope=all")["messages"]
            oldrows=[r for r in rows if r["id"] in before]
            check(131,len(after)==len(before) and all(after[i][:3]==before[i] for i in before) and bool(oldrows),
                  {"rawBodiesPreserved":len(after),"visibleMainRows":len(oldrows)})
            for role,line,expected in (("agent",135,"consultation"),("user",140,"")):
                relevant=[i for i,v in before.items() if v[1]==role]
                public=[r for r in oldrows if r["role"]==role]
                classifications={str(after[i][3] or "") for i in relevant}
                check(line,bool(public) and classifications=={expected} and all((r.get("category") or "")==expected for r in public),
                      {"historicalRows":len(relevant),"visibleMainRows":len(public),"actualCategories":sorted(classifications)})
            check(144,all(r.get("sessionPath") for r in oldrows),{"visibleRowsWithSessionPath":sum(bool(r.get("sessionPath")) for r in oldrows)})
            result["pass"]=True
    except Exception as exc:
        result["pass"]=False
        result["failure"]=str(exc)
    finally:
        if server is not None and server.poll() is None:
            server.terminate()
            try:
                server.wait(timeout=6)
            except subprocess.TimeoutExpired:
                server.kill();server.wait(timeout=4)
        (out/"result.json").write_text(json.dumps(result,ensure_ascii=False,indent=2)+"\n",encoding="utf-8")
    return result


if __name__=="__main__":
    arg=argparse.ArgumentParser(description=__doc__)
    arg.add_argument("--repo",type=pathlib.Path,required=True)
    arg.add_argument("--manifest",type=pathlib.Path,required=True)
    arg.add_argument("--exe",type=pathlib.Path)
    arg.add_argument("--out",type=pathlib.Path,required=True)
    arg.add_argument("--port",type=int,default=0)
    a=arg.parse_args()
    result=run(a.repo.resolve(),a.manifest,a.out.resolve(),a.port,a.exe)
    print(json.dumps({"pass":result["pass"],"checks":len(result["checks"]),"result":str(a.out/"result.json")}))
    raise SystemExit(0 if result["pass"] else 1)
