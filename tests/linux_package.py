"""Loopback smoke test for the Linux tarball. Run on Linux from the project root."""
from pathlib import Path
import base64
import http.cookiejar
import json
import re
import secrets
import socket
import subprocess
import tarfile
import tempfile
import urllib.error
import urllib.request

def run_service(exe, password, first):
    jar=http.cookiejar.CookieJar()
    opener=urllib.request.build_opener(urllib.request.ProxyHandler({}),urllib.request.HTTPCookieProcessor(jar))
    service=subprocess.Popen([str(exe),"-admin","127.0.0.1:0"],stderr=subprocess.PIPE,text=True)
    try:
        for line in service.stderr:
            m=re.search(r"http://127\.0\.0\.1:\d+",line)
            if m:
                url=m[0]
                break
        else:
            raise RuntimeError("Receiver failed to start")
        def api(path,body=None):
            req=urllib.request.Request(url+"/api/"+path,None if body is None else json.dumps(body).encode(),headers={"X-RuleRelay":"1","Content-Type":"application/json"})
            return json.load(opener.open(req,timeout=5))
        assert b"RuleRelay" in opener.open(url,timeout=5).read()
        assert api("session")["setup"]==first
        login={"password":password}
        if first:
            login["code"]=(exe.parent/"receiver-data/setup.txt").read_text()
        assert api("login",login)["ok"]
        if first:
            with socket.socket() as s:
                s.bind(("127.0.0.1",0))
                local="127.0.0.1:"+str(s.getsockname()[1])
            api("network",{"listen":local,"address":local})
            def node(name,port):
                raw=json.dumps({"v":"2","ps":name,"add":"127.0.0.1","port":port,
                                "net":"tcp","id":"48f86333-404e-48d6-b77a-48bac5ce02a6"}).encode()
                return "vmess://"+base64.b64encode(raw).decode()
            share,other=node("test-line",1),node("group-line",2)
            assert api("lines/import",{"links":"\n".join([share,share,other])})["duplicates"]==1
            lines=api("status")["lines"]
            assert not lines["selected"] and not lines["auto"]
            assert not lines["subscription"]["configured"]
            try:
                api("lines/subscription",{"url":"https://127.0.0.1/feed?token=fixture-token"})
                raise AssertionError("unexpected access to loopback subscription")
            except urllib.error.HTTPError as error:
                assert error.code==400 and b"fixture-token" not in error.read()
            assert api("lines/select",{"id":lines["nodes"][0]["id"]})["ok"]
            for name in ["group-user", "individual-user"]:
                api("peer",{"op":"save", "name":name, "enabled":True})
            members=[p["id"] for p in api("status")["peers"]]
            api("groups",{"op":"save","name":"Engineering","members":members,
                          "primary":lines["nodes"][1]["id"]})
            api("routing",{"op":"save","peerId":members[1],"groupId":api("status")["groups"][0]["id"],
                           "primary":lines["nodes"][0]["id"]})
            api("run",{"running":True})
        state=api("status")
        assert state["lines"]["selected"]==state["lines"]["nodes"][0]["id"]
        assert not state["lines"]["subscription"]["configured"]
        assert state["lines"]["subscriptions"]==[]
        group=state["groups"][0]
        inherited, personal=[state["routing"][str(p["id"])] for p in state["peers"]]
        assert inherited["groupId"]==personal["groupId"]==group["id"]
        assert inherited["effectiveId"]==group["plan"]["primary"]==state["lines"]["nodes"][1]["id"]
        assert personal["effectiveId"]==personal["plan"]["primary"]==state["lines"]["selected"]
        assert state["running"] and state["ruleCount"]==228
        return state["fingerprint"]
    finally:
        service.terminate()
        assert service.wait(timeout=8)==0

with tempfile.TemporaryDirectory() as work:
    with tarfile.open("dist/RuleRelay-Receiver-Linux-x64.tar.gz") as tar:
        tar.extractall(work,filter="data")
    exe=Path(work)/"RuleRelay-Receiver-Linux-x64/rulerelay-receiver"
    password=secrets.token_hex(16)
    assert run_service(exe,password,True)==run_service(exe,password,False)
    print("Linux archive OK (startup, login, TLS, SIGTERM, restart, certificate, global, group and personal routes)")
