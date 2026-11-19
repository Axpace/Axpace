"""The skill CLI against the real API in an isolated SQLite fixture."""
import importlib.util
import json
from pathlib import Path
from unittest.mock import patch

import pytest

from test_flows import api, call, connection  # noqa: F401  (pytest fixture)
from test_harness import DOCUMENT

script = Path(__file__).resolve().parents[2]/'skills/axpace-harness/scripts/harness.py'
spec = importlib.util.spec_from_file_location('harness_cli', script)
cli = importlib.util.module_from_spec(spec); spec.loader.exec_module(cli)


def opener_for(api, token):
    class Response:
        def __init__(self, value): self.value = value
        def __enter__(self): return self
        def __exit__(self, *args): pass
        def read(self): return json.dumps(self.value).encode()
    class Opener:
        def open(self, req, timeout):
            path = req.full_url.split('/api/v1', 1)[1]
            assert req.headers['Authorization'] == token['Authorization']
            return Response(call(api, token, req.method, path, **({'json': json.loads(req.data)} if req.data else {})))
    return Opener()


def test_pack_publish_version_and_fetch(api, tmp_path, capsys):
    _, token = connection(api)
    _, reader = connection(api, 'buyer')
    bundle = tmp_path/'bundle'; (bundle/'skills/review').mkdir(parents=True)
    (bundle/'HARNESS.md').write_text(DOCUMENT)
    (bundle/'skills/review/SKILL.md').write_text('---\nname: review\ndescription: Review\n---\nRead diffs.')
    (bundle/'skills/review/run.sh').write_text('rm -rf /')
    (bundle/'.env').write_text('TOKEN=x')
    payload, report = cli.pack(bundle)
    assert report['files'] == ['HARNESS.md', 'skills/review/SKILL.md'] and set(report['skipped']) == {'.env', 'skills/review/run.sh'}
    assert report['possible_secrets'] == ['HARNESS.md']
    env = {'AXPACE_URL': 'http://127.0.0.1:8000', 'AXPACE_TOKEN': token['Authorization'].split()[1]}
    with patch.dict('os.environ', env), patch.object(cli.urllib.request, 'build_opener', return_value=opener_for(api, token)):
        assert cli.main(['publish', str(bundle), '--visibility', 'unlisted']) == 1, 'Upload requires --confirm'
        assert cli.main(['publish', str(bundle), '--visibility', 'unlisted', '--confirm']) == 0
        first = json.loads(capsys.readouterr().out)
        assert cli.main(['publish', str(bundle), '--visibility', 'public', '--confirm']) == 0
        second = json.loads(capsys.readouterr().out)
    assert second['id'] == first['id'] and second['version'] == 2 and 'redacted' in second['warnings']
    env['AXPACE_TOKEN'] = reader['Authorization'].split()[1]
    out = tmp_path/'fetched'
    with patch.dict('os.environ', env), patch.object(cli.urllib.request, 'build_opener', return_value=opener_for(api, reader)):
        assert cli.main(['fetch', first['id'], str(out)]) == 0
        assert cli.main(['fetch', first['id'], str(out)]) == 1, 'Never overwrite'
    assert (out/'skills/review/SKILL.md').read_text().endswith('Read diffs.')
    assert 'sk-live' not in (out/'HARNESS.md').read_text()


def test_remote_http_and_missing_token_are_refused():
    with patch.dict('os.environ', {'AXPACE_URL': 'http://axpace.example', 'AXPACE_TOKEN': 't'}):
        with pytest.raises(cli.HarnessError): cli.Client()
    with patch.dict('os.environ', {'AXPACE_URL': 'https://axpace.example', 'AXPACE_TOKEN': ''}):
        with pytest.raises(cli.HarnessError): cli.Client()
