from pathlib import Path
import runpy
from types import SimpleNamespace


def test_worker_httpx_empty_response_and_streaming_passthrough():
    fix = runpy.run_path(str(Path(__file__).resolve().parents[2] / 'deploy/cloudflare/src/httpx_compat.py'))['fix_empty_responses']
    calls = []
    transport = SimpleNamespace(_js_response_to_python=lambda *args: calls.append(args) or 'streaming')
    fix(transport)
    empty = SimpleNamespace(status=204, body=None, headers=SimpleNamespace(entries=lambda: [('x-test', 'preserved')]))
    response = transport._js_response_to_python(None, empty, 20, None)
    assert response.status_code == 204 and response.content == b'' and response.headers['x-test'] == 'preserved'
    assert not calls
    nonempty = SimpleNamespace(body=object())
    assert transport._js_response_to_python('stream', nonempty, 20, 'controller') == 'streaming'
    assert calls == [('stream', nonempty, 20, 'controller')]
