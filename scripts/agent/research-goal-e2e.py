#!/usr/bin/env python3
"""Live public evidence -> model DAG -> verification -> simulated local HITL.

Only the two fixed public package files are disclosed. Uses an isolated daemon;
never approves production items. Model credentials remain in the supplied private
environment file. Same-content follow-up is observed after a real 300-second cycle.
"""
import argparse
from datetime import datetime
import hashlib
import ipaddress
import json
import os
from pathlib import Path
import shutil
import socket
import subprocess
import tempfile
import time
import urllib.error
import urllib.request

SOURCES = [
    {"id": "pi", "url": "https://raw.githubusercontent.com/earendil-works/pi/main/packages/coding-agent/package.json"},
    {"id": "superagent", "url": "https://raw.githubusercontent.com/superagent-ai/superagent/main/sdk/typescript/package.json"},
]


def require(value, code):
    if not value:
        raise AssertionError(code)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", required=True, type=Path)
    parser.add_argument("--model-adapter", required=True, type=Path)
    parser.add_argument("--model-env", required=True, type=Path)
    parser.add_argument("--node", default=shutil.which("node"))
    parser.add_argument("--research-ip", action="append", default=[])
    parser.add_argument("--evidence", required=True, type=Path)
    args = parser.parse_args()
    require(args.node, "node_unavailable")
    for address in args.research_ip:
        require(ipaddress.ip_address(address).is_global, "research_ip_not_public")
    binary = str(args.binary.resolve(strict=True))
    adapter = str(args.model_adapter.resolve(strict=True))
    model_env = str(args.model_env.resolve(strict=True))
    with tempfile.TemporaryDirectory(prefix="atrium-research-goal-e2e-") as temporary:
        root = Path(temporary)
        config, state = root / "config.json", root / "state"
        subprocess.run([binary, "init", "--config", str(config), "--data-dir", str(state)], capture_output=True, check=True, timeout=15)
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            port = sock.getsockname()[1]
        cfg = json.loads(config.read_text())
        cfg.update(listen=f"127.0.0.1:{port}", sources=[], workspace="", document_sources={}, development_sources={},
                   mcp_config="", perceive_atrium=False, desktop_notifications=False, model_plans=False,
                   node_path=args.node, adapter_path=adapter, model_env_file=model_env, model_data_policy="approval",
                   runner_root="", runner_adapter_path="", runner_python_path="", workers=2,
                   poll_seconds=5, task_timeout_seconds=180, max_tasks_per_hour=36,
                   research_hosts=["raw.githubusercontent.com"],
                   research_ips={"raw.githubusercontent.com": args.research_ip} if args.research_ip else {},
                   public_monitors=[{"id":"packages","title":"Public package evidence","sources":SOURCES,"interval_seconds":300,"priority":50}],
                   public_research_goals=[{"id":"package-brief","title":"Public package comparison","monitor_id":"packages",
                       "objective":"Compare the supplied public Pi and Superagent package metadata. Identify exact name/version/license/Node requirements and clearly label unverified recommendations. Use only supplied evidence.",
                       "profile":"package-metadata-v1","priority":50}])
        config.write_text(json.dumps(cfg))
        config.chmod(0o600)
        token = (state / "dashboard.token").read_text().strip()
        origin = f"http://127.0.0.1:{port}"
        opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
        log = (root / "service.log").open("wb")
        process = None
        approvals = set()

        def start():
            return subprocess.Popen([binary,"serve","--config",str(config)],stdout=log,stderr=log,
                                    env={"PATH":"/usr/bin:/bin:/opt/homebrew/bin","LANG":"C.UTF-8"})

        def api(path, body=None):
            headers = {"Authorization":"Bearer "+token,"Origin":origin}
            if body is not None:
                headers["Content-Type"] = "application/json"
            request = urllib.request.Request(origin+path,headers=headers,data=None if body is None else json.dumps(body).encode())
            with opener.open(request,timeout=5) as response:
                raw = response.read(2*1024*1024+1)
            require(len(raw)<=2*1024*1024,"api_limit")
            return raw

        def read(path):
            return json.loads(api(path))

        def wait_for(predicate, timeout=600, approve=False):
            deadline, next_log = time.monotonic()+timeout, 0
            while time.monotonic()<deadline:
                require(process.poll() is None,"daemon_exited")
                try:
                    snapshot = read("/api/snapshot")
                    goals = read("/api/research-goals")
                    require(not any(g["state"]=="needs_review" for g in goals["goals"]),"research_needs_review")
                    if approve:
                        for item in snapshot["outbox"]:
                            if item["status"]!="pending" or item["id"] in approvals:
                                continue
                            task = next(t for t in snapshot["tasks"] if t["id"]==item["task_id"])
                            require(task["kind"].startswith("public.research.") or task["kind"]=="delivery.review","unexpected_approval")
                            # Explicit synthetic reviewer of this isolated public-only run.
                            api("/api/outbox/"+item["id"]+"/decision",{"digest":item["digest"],"approve":True})
                            approvals.add(item["id"])
                    result = predicate(snapshot,goals)
                    if result:
                        return result
                except urllib.error.HTTPError as error:
                    raise AssertionError("http_request_failed_"+str(error.code)) from None
                except (urllib.error.URLError,ConnectionError):
                    pass
                if time.monotonic()>=next_log:
                    print(json.dumps({"phase":"awaiting_public_research","simulated_approvals":len(approvals)}),flush=True)
                    next_log=time.monotonic()+30
                time.sleep(.5)
            raise AssertionError("research_wait_timeout")

        def verify_artifacts(snapshot):
            for task in snapshot["tasks"]:
                if task["status"]!="succeeded":
                    continue
                for index,item in enumerate(task["result"].get("artifacts",[])):
                    raw=api(f"/api/tasks/{task['id']}/artifacts/{index}")
                    require(len(raw)==item["bytes"] and hashlib.sha256(raw).hexdigest()==item["sha256"],"artifact_integrity")

        try:
            process=start()
            snapshot,goals=wait_for(lambda s,g:(s,g) if any(r["state"]=="delivered" for r in g["runs"]) else None,approve=True)
            require(len(goals["runs"])==1,"unexpected_initial_runs")
            run=goals["runs"][0]
            verify_artifacts(snapshot)
            verification=next(t for t in snapshot["tasks"] if t["id"]==run["validation_task_id"])
            proof=verification["result"]["data"]
            require(proof["verification"]=="evidence_consistent" and proof["issues"]==[],"verification_not_consistent")
            analyses=[t for t in snapshot["tasks"] if t["kind"]=="public.research.analyze"]
            require(len(analyses)==2,"analysis_count")
            windows=[]
            for task in analyses:
                actual=next(r for r in snapshot["runs"] if r["id"]==task["run_id"])
                require(actual["status"]=="succeeded","analysis_run_failed")
                windows.append(tuple(datetime.fromisoformat(actual[k].replace("Z","+00:00")) for k in ("started_at","finished_at")))
            require(max(w[0] for w in windows)<min(w[1] for w in windows),"analyses_not_parallel")
            attempts=sum(t["attempts"] for t in snapshot["tasks"] if t["kind"] in ("public.research.plan","public.research.analyze","public.research.synthesize"))
            require(4<=attempts<=6,"model_attempt_bound")
            original_run=run["id"]
            process.terminate();process.wait(timeout=15)
            process=start()
            wait_for(lambda s,g:g if any(r["id"]==original_run and r["state"]=="delivered" for r in g["runs"]) else None,timeout=45)
            def followed(s,g):
                cycles=read("/api/public-monitors")["cycles"]
                accepted=[c for c in cycles if c["state"]=="accepted"]
                return (s,g,accepted) if len(accepted)>=2 else None
            snapshot,goals,cycles=wait_for(followed,timeout=380)
            first,second=sorted(cycles,key=lambda c:c["created_at"])[:2]
            followup_seconds=(datetime.fromisoformat(second["created_at"].replace("Z","+00:00"))-datetime.fromisoformat(first["finished_at"].replace("Z","+00:00"))).total_seconds()
            require(followup_seconds>=300,"followup_before_due")
            require(second["classification"]=="unchanged","upstream_changed_rerun_required")
            # Let the next reconciliation consume the accepted unchanged cycle.
            wait_for(lambda s,g:g if g["goals"][0].get("last_considered_cycle_id")==second["id"] else None,timeout=30)
            snapshot=read("/api/snapshot");goals=read("/api/research-goals")
            require(len(goals["runs"])==1 and goals["runs"][0]["id"]==original_run,"duplicate_research_run")
            require(sum(t["attempts"] for t in snapshot["tasks"] if t["kind"].startswith("public.research.") and t["kind"]!="public.research.verify")==attempts,"duplicate_model_attempt")
            require(not any(a["status"]=="pending" for a in snapshot["outbox"]),"unexpected_pending_approval")
            verify_artifacts(snapshot)
            report={"status":"passed","public_sources":SOURCES,"private_sources":0,"model_attempts":attempts,
                    "parallel_analysis_verified":True,"typed_evidence_consistent":True,"artifact_hashes_verified":True,
                    "local_hitl":"simulated_reviewer_in_isolated_daemon","simulated_approvals":len(approvals),
                    "restart_dedup_verified":True,"configured_followup_seconds":300,"observed_followup_seconds":followup_seconds,"unchanged_no_new_model_or_approval":True,
                    "repair_round":run["repair_round"],"recommendations":"unverified","production_approvals_changed":False}
            with args.evidence.open("x") as output:
                json.dump(report,output,ensure_ascii=False,indent=2);output.write("\n")
            print(json.dumps(report,ensure_ascii=False),flush=True)
        finally:
            if process is not None and process.poll() is None:
                process.terminate()
                try:process.wait(timeout=15)
                except subprocess.TimeoutExpired:process.kill();process.wait(timeout=5)
            log.close()


if __name__=="__main__":
    main()
