"""Plugin contract check against the real Axpace API and isolated SQLite fixture."""
import importlib.util
import json
from pathlib import Path
from unittest.mock import patch

from test_flows import api, call, P

spec = importlib.util.spec_from_file_location('export_check', Path(__file__).resolve().parents[2]/'plugins/axpace-session-export/tests/check.py')
check = importlib.util.module_from_spec(spec); spec.loader.exec_module(check)


def test_export_preview_publish_and_private_readback(api, tmp_path):
    evidence=check.fixture(tmp_path)
    config,payload=check.m.build(evidence,check.workflow(evidence))
    preview=call(api,'creator','POST','/configuration-imports/preview',json={'documents':[{'name':'config.json','text':json.dumps(config)}]})
    assert preview['inventory']['plugins']==['Figma']
    assert preview['configuration']==payload['configuration']
    class Response:
        def __init__(self, value): self.value=value
        def __enter__(self): return self
        def __exit__(self, *args): pass
        def read(self): return json.dumps(self.value).encode()
    class Opener:
        def open(self, req, timeout):
            path=req.full_url.split('/api/v1',1)[1]
            return Response(call(api,'creator',req.method,path,**({'json':json.loads(req.data)} if req.data else {})))
    receipt=tmp_path/'receipt.json'
    with patch.dict('os.environ',{'AXPACE_URL':'http://127.0.0.1:8000','AXPACE_ACCESS_TOKEN':'test-token'}), patch.object(check.m.urllib.request,'build_opener',return_value=Opener()):
        first=check.m.publish(payload,receipt)
        second=check.m.publish(payload,receipt)
        assert first==second and first['status']=='verified'
        catalog=call(api,'creator','GET','/catalog')
        assert len(catalog['environments'])==1
        public=call(api,'buyer','GET','/environments/'+first['id'])
        assert 'configuration' not in public and 'tools' not in public
        state=json.loads(receipt.read_text()); state.pop('id'); check.m.write(receipt,state)
        try: check.m.publish(payload,receipt)
        except ValueError as exc: assert 'uncertain' in str(exc)
        else: raise AssertionError('Uncertain write was retried')
