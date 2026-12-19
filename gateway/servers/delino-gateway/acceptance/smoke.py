# SPDX-License-Identifier: Apache-2.0
# /// script
# requires-python = ">=3.11"
# dependencies = ["openai==2.54.0", "httpx==0.29.0", "anthropic==2.23.0", "httpx2==2.18.1", "google-genai==3.12.0"]
# ///
"""Exercise two disposable local replicas through the CLI and native SDKs."""

import argparse
import ipaddress
import json
import math
import os
import platform
import subprocess
import sys
import time
import uuid
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack
from threading import Barrier
from urllib.parse import urlsplit

import anthropic
import httpx
import httpx2
import openai
from google import genai


class Failure(Exception):
    """A safe diagnostic with no credentials, URLs or response bodies."""


def require(condition, message):
    if not condition:
        raise Failure(message)


def loopback(origin):
    url = urlsplit(origin)
    require(
        url.scheme == "http"
        and url.path in ("", "/")
        and not (url.query or url.fragment or url.username or url.password)
        and ipaddress.ip_address(url.hostname).is_loopback
        and url.port
        and url.netloc
        in (f"{url.hostname}:{url.port}", f"[{url.hostname}]:{url.port}"),
        "Expected a loopback HTTP origin with an explicit port.",
    )
    return origin.rstrip("/")


def native_calls(rpc, primary, replica, suffix):
    """Exercise SDK serialization and parsing with local scripted responses."""
    provider, alias = "native-" + suffix, "api-" + suffix
    responses = [
        {
            "object": "list",
            "model": "native",
            "data": [{"object": "embedding", "index": 0, "embedding": [0.5]}],
            "usage": {"prompt_tokens": 1, "total_tokens": 1},
        },
        {
            "id": "msg_mock",
            "type": "message",
            "role": "assistant",
            "model": "native",
            "content": [{"type": "text", "text": "Mock"}],
            "stop_reason": "end_turn",
            "stop_sequence": None,
            "usage": {"input_tokens": 1, "output_tokens": 1},
        },
        {"input_tokens": 3},
        {
            "candidates": [
                {
                    "content": {"role": "model", "parts": [{"text": "Mock"}]},
                    "finishReason": "STOP",
                    "index": 0,
                }
            ]
        },
        {"totalTokens": 4},
    ]

    def local_client(origin, transport=httpx):
        def check(request):
            url = request.url
            require(str(url).startswith(origin + "/"), "SDK left the local endpoint.")

        return transport.Client(
            trust_env=False,
            follow_redirects=False,
            event_hooks={"request": [check]},
            timeout=30,
        )

    with ExitStack() as stack:
        rpc(
            "provider.set",
            Name=provider,
            Mock=True,
            CreateOnly=True,
            Steps=[{"Body": json.dumps(body)} for body in responses],
        )
        stack.callback(rpc, "provider.delete", Name=provider)
        rpc(
            "alias.set",
            Name=alias,
            Routes=[
                {"Provider": provider, "Model": "native", "Free": True, "Context": 8192}
            ],
        )
        stack.callback(rpc, "alias.delete", Name=alias)
        key = rpc("key.issue", Name=alias, Providers=[provider])
        stack.callback(rpc, "key.revoke", KeyID=key["KeyID"])
        token = key["Token"]
        ai = stack.enter_context(
            openai.OpenAI(
                api_key=token,
                base_url=primary + "/v1",
                max_retries=0,
                http_client=local_client(primary),
            )
        )
        vector = ai.embeddings.create(
            model=alias, input="ping", encoding_format="float"
        )
        require(vector.data[0].embedding == [0.5], "Embedding mismatch.")

        messages = stack.enter_context(
            anthropic.Anthropic(
                api_key=token,
                base_url=replica,
                max_retries=0,
                http_client=local_client(replica, httpx2),
            )
        ).messages
        prompt = [{"role": "user", "content": "ping"}]
        message = messages.create(model=alias, messages=prompt, max_tokens=16)
        require(message.content[0].text == "Mock", "Message mismatch.")
        count = messages.count_tokens(model=alias, messages=prompt)
        require(count.input_tokens == 3, "Anthropic token count mismatch.")

        client = stack.enter_context(
            genai.Client(
                api_key=token,
                vertexai=False,
                http_options=genai.types.HttpOptions(
                    base_url=primary,
                    api_version="v1beta",
                    httpx_client=stack.enter_context(local_client(primary)),
                    retry_options=genai.types.HttpRetryOptions(attempts=1),
                ),
            )
        )
        generated = client.models.generate_content(model=alias, contents="ping")
        require(generated.text == "Mock", "Gemini content mismatch.")
        count = client.models.count_tokens(model=alias, contents="ping")
        require(count.total_tokens == 4, "Gemini token count mismatch.")

        deadline = time.monotonic() + 10
        while True:
            rows = [r for r in rpc("request.list") if r["Key"] == key["KeyID"]]
            if len(rows) == len(responses) and all(
                r["Status"] == "completed"
                and r["Mock"]
                and r["Provider"] == provider
                and r["Model"] == "native"
                and len(r["Attempts"]) == 1
                for r in rows
            ):
                break
            require(time.monotonic() < deadline, "Unexpected SDK attempts.")
            time.sleep(0.05)
        require(
            rpc("usage.get", Key=key["KeyID"])["Requests"] == 0, "SDK calls billed."
        )


def run(args):
    # This run must not inherit the operator's upstream SDK settings.
    for name in list(os.environ):
        if name.startswith(("OPENAI_", "ANTHROPIC_", "GOOGLE_", "GEMINI_")):
            del os.environ[name]
    primary = loopback(os.environ["DELINO_GATEWAY_URL"])
    replica = loopback(args.replica)
    require(primary != replica, "Specify two different replicas.")
    require(
        2 <= args.concurrency <= args.requests, "Invalid concurrency or request count."
    )
    env = {
        name: os.environ[name]
        for name in ("PATH", "DELINO_GATEWAY_TOKEN", "DELINO_GATEWAY_WORKSPACE")
    }

    def rpc(action, **fields):
        result = subprocess.run(
            [args.cli, "rpc", action, "--input", "-", "--json"],
            env={**env, "DELINO_GATEWAY_URL": primary},
            input=json.dumps(fields),
            text=True,
            capture_output=True,
            check=False,
            timeout=30,
        )
        require(result.returncode == 0, f"CLI failed during {action}.")
        return json.loads(result.stdout)

    suffix = uuid.uuid4().hex
    provider, alias = f"mock-{suffix}", f"sdk-{suffix}"

    def bind(model):
        route = {
            "Provider": provider,
            "Model": model,
            "Free": True,
            "Context": 8192,
            "Features": ["streaming"],
        }
        rpc("alias.set", Name=alias, Routes=[route])

    with ExitStack() as stack:
        # Refuse to run alongside real providers or any configured shadow copy.
        cfg = rpc("config.get")
        require(
            not cfg.get("ShadowPercent")
            and not cfg.get("StoreResults")
            and all(p["Mock"] for p in (cfg.get("Providers") or {}).values()),
            "Use a disposable Mock workspace with cache and shadow disabled.",
        )
        native_calls(rpc, primary, replica, suffix)
        rpc("provider.set", Name=provider, Mock=True, CreateOnly=True)
        stack.callback(rpc, "provider.delete", Name=provider)
        bind("first")
        stack.callback(rpc, "alias.delete", Name=alias)
        key = rpc("key.issue", Name=alias, Providers=[provider])
        stack.callback(rpc, "key.revoke", KeyID=key["KeyID"])
        rpc("policy.get", Key=key["KeyID"])

        clients = [
            stack.enter_context(
                openai.OpenAI(
                    api_key=key["Token"],
                    base_url=origin + "/v1",
                    max_retries=0,
                    timeout=30,
                    http_client=httpx.Client(trust_env=False, follow_redirects=False),
                )
            )
            for origin in (primary, replica)
        ]

        def chat(index, *, idem=None, prompt="ping"):
            start = time.perf_counter()
            try:
                response = clients[index % 2].chat.completions.with_raw_response.create(
                    model=alias,
                    messages=[{"role": "user", "content": prompt}],
                    extra_headers={"Idempotency-Key": idem} if idem else {},
                )
                if response.status_code == 200:
                    require(
                        response.parse().choices[0].message.content == "Mock",
                        "Invalid Mock result.",
                    )
            except openai.APIStatusError as exc:
                response = exc.response
            elapsed_ms = (time.perf_counter() - start) * 1000
            return response.status_code, response.headers["x-request-id"], elapsed_ms

        def verify(request_id, model):
            # Response delivery can precede the final settlement transaction.
            deadline = time.monotonic() + 10
            while True:
                row = rpc("request.get", ID=request_id)
                if row["Status"] != "running" or time.monotonic() >= deadline:
                    break
                time.sleep(0.05)
            require(
                row["Status"] == "completed"
                and row["Mock"]
                and row["Provider"] == provider
                and row["Model"] == model
                and row["Alias"] == alias
                and len(row["Attempts"]) == 1,
                "Expected one completed attempt for the selected Mock model.",
            )

        code, request_id, _ = chat(0)
        require(code == 200, "First SDK call failed.")
        verify(request_id, "first")
        bind("second")
        code, request_id, _ = chat(0)
        require(code == 200, "SDK call after alias change failed.")
        verify(request_id, "second")

        with clients[1].chat.completions.create(
            model=alias,
            messages=[{"role": "user", "content": "ping"}],
            stream=True,
        ) as stream:
            content = "".join(
                chunk.choices[0].delta.content or ""
                for chunk in stream
                if chunk.choices
            )
        require(content == "Mock", "Invalid Mock stream.")

        barrier = Barrier(2, timeout=10)

        def race(index):
            barrier.wait()
            return chat(index, idem=suffix)

        with ThreadPoolExecutor(max_workers=args.concurrency) as pool:
            pair = list(pool.map(race, range(2)))
            codes = sorted(item[0] for item in pair)
            require(
                codes in ([200, 202], [200, 409]) and pair[0][1] == pair[1][1],
                "Replica race did not return a single request identity.",
            )
            verify(pair[0][1], "second")
            require(
                chat(1, idem=suffix, prompt="different")[0] == 409,
                "Expected a conflict.",
            )

            start = time.perf_counter()
            results = list(pool.map(chat, range(args.requests)))
            seconds = time.perf_counter() - start

        require(all(code == 200 for code, _, _ in results), "Load request failed.")
        require(
            len({rid for _, rid, _ in results}) == args.requests,
            "Duplicate request IDs.",
        )
        # Check every load result after draining outstanding settlements. The
        # timed interval excludes management traffic and this read-only check.
        expected = {rid for _, rid, _ in results}
        deadline = time.monotonic() + 10
        while True:
            rows = [row for row in rpc("request.list") if row["ID"] in expected]
            if len(rows) == len(expected) and all(
                row["Status"] == "completed" for row in rows
            ):
                break
            require(time.monotonic() < deadline, "Incomplete load settlement.")
            time.sleep(0.05)
        require(
            all(
                row["Mock"]
                and row["Provider"] == provider
                and row["Model"] == "second"
                and len(row["Attempts"]) == 1
                for row in rows
            ),
            "Unexpected route or attempt count under load.",
        )
        usage = rpc("usage.get", Key=key["KeyID"])
        require(
            usage["Requests"] == usage["MicroUSD"] == usage["Tokens"] == 0,
            "Mock usage billed.",
        )
        timings = sorted(ms for _, _, ms in results)

    return {
        "workload": "Mock chat completions, one user message, no streaming",
        "openai": openai.__version__,
        "anthropic": anthropic.__version__,
        "google-genai": genai.__version__,
        "python": platform.python_version(),
        "client_os": platform.system(),
        "client_arch": platform.machine(),
        "replicas": 2,
        "duplicate_status": codes,
        "requests": args.requests,
        "concurrency": args.concurrency,
        "elapsed_seconds": round(seconds, 4),
        "requests_per_second": round(args.requests / seconds, 2),
        "latency_ms": {
            f"p{p}": round(timings[math.ceil(p * len(timings) / 100) - 1], 2)
            for p in (50, 95, 99, 100)
        },
    }


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--cli", default="delino-gateway")
    parser.add_argument("--replica", required=True)
    parser.add_argument("--requests", type=int, default=40)
    parser.add_argument("--concurrency", type=int, default=4)
    try:
        print(json.dumps(run(parser.parse_args()), indent=2))
    except Failure as error:
        sys.exit(str(error))
    except (
        LookupError,
        ValueError,
        TypeError,
        AttributeError,
        OSError,
        TimeoutError,
        subprocess.SubprocessError,
        openai.OpenAIError,
        anthropic.APIError,
        genai.errors.APIError,
        httpx.HTTPError,
        httpx2.HTTPError,
    ) as error:
        # SDK exceptions can include upstream response bodies and URLs.
        sys.exit(
            f"Acceptance failed ({type(error).__name__}). Check the local installation."
        )
