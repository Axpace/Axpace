"""Run with python3; synthetic logs never touch the user's history."""
import importlib.util
import json
from pathlib import Path
import tempfile

script = Path(__file__).resolve().parents[1]/'skills/export-sessions/scripts/sessions.py'
spec = importlib.util.spec_from_file_location('sessions', script)
m = importlib.util.module_from_spec(spec); spec.loader.exec_module(m)


def workflow(evidence):
    ids = [t['id'] for s in evidence['sessions'] for t in s['tasks']]
    return {'steps': [{'id': 'verify', 'title': 'Verify changes', 'task_ids': ids, 'basis': 'observed', 'depends_on': [],
                       **{k: 'unknown' for k in ('inputs', 'outputs', 'completion', 'condition', 'retry', 'changes_from_observed')}}]}


def fixture(base):
    project = base/'project'; project.mkdir()
    home = base/'codex'; logs = home/'sessions'; logs.mkdir(parents=True)
    timestamp = '2026-01-01T00:00:00Z'
    def event(kind, payload):
        return {'timestamp': timestamp, 'type': kind, 'payload': payload}
    rows = [event('session_meta', {'id':'s1', 'cwd':str(project), 'timestamp':timestamp}),
            event('event_msg', {'type':'task_started','turn_id':'t1'}),
            event('turn_context', {'turn_id':'t1','model':'recorded-model','effort':'high'}),
            event('response_item', {'type':'message','role':'user','content':[{'type':'input_text','text':'Fix tests password=private-example'}]}),
            event('response_item', {'type':'custom_tool_call','id':'wrapper','call_id':'w','name':'exec','input':'await tools.exec_command({cmd:"cat /x/skill/SKILL.md"}); tools.not_executed({})'}),
            event('event_msg', {'type':'item_completed','thread_id':'s1','turn_id':'t1','item':{'type':'CommandExecution','id':'c1','command':['cat','/x/skill/SKILL.md'],'exit_code':0,'status':'completed'}}),
            event('response_item', {'type':'function_call','call_id':'c1','name':'exec_command','arguments':'{"cmd":"cat /x/skill/SKILL.md"}'}),
            event('event_msg', {'type':'item_completed','thread_id':'s1','turn_id':'t1','item':{'type':'McpToolCall','id':'m1','server':'codex_apps','tool':'figma.use_figma','appName':'Figma','status':'completed','result':{'isError':False}}}),
            event('event_msg', {'type':'task_complete','turn_id':'t1'})]
    (logs/'one.jsonl').write_text('\n'.join(map(json.dumps, rows))+'\n{broken')
    # A replayed item from another thread must not be counted.
    child = [event('session_meta', {'id':'s2','cwd':str(project),'timestamp':timestamp}), rows[5]]
    (logs/'child.jsonl').write_text('\n'.join(map(json.dumps,child)))
    other = [event('session_meta', {'id':'other','cwd':str(project)+'-other'}), *rows[1:]]
    (logs/'other.jsonl').write_text('\n'.join(map(json.dumps,other)))
    return m.extract(project, home)


def check():
    with tempfile.TemporaryDirectory() as name:
        e = fixture(Path(name)); calls=e['sessions'][0]['tasks'][0]['calls']
        assert len(e['sessions']) == 1
        assert e['tool_counts'] == {'terminal':1,'codex_apps.figma.use_figma':1}
        assert len(calls) == 3 and calls[0]['count_kind'] == 'wrapper'
        assert calls[1]['skills_read'] == ['/x/skill/SKILL.md']
        assert 'private-example' not in json.dumps(e)
        assert e['coverage']['warnings']
        w=workflow(e); config,payload=m.build(e,w)
        assert w['steps'][0]['observed_models'] == [{'model':'recorded-model','reasoning_effort':'high'}]
        assert payload['public_fields'] == [] and config['axpace_session_export']['executable'] is False
        for change in ('reference','cycle'):
            w=workflow(e)
            if change=='reference': w['steps'][0]['task_ids']=['missing']
            else: w['steps'][0]['depends_on']=['verify']
            try: m.build(e,w)
            except ValueError: pass
            else: raise AssertionError(change)
        assert m.call_detail({'type':'CommandExecution','command':'cat tests.py; echo writer/SKILL.md','exit_code':0})['skills_read'] == []
        assert m.call_detail({'type':'CommandExecution','command':'cat /x/SKILL.md','exit_code':1})['skills_read'] == []
        # Child snapshots rewrite event timestamps but keep the parent's started_at.
        child=Path(name)/'codex/sessions/replay.jsonl'
        rows=[{'type':'session_meta','payload':{'id':'child','cwd':str(Path(name)/'project'),'parent_thread_id':'s1','timestamp':'2026-01-02T00:00:00Z'}},
              {'type':'event_msg','payload':{'type':'task_started','turn_id':'old','started_at':1767225600}},
              {'type':'turn_context','payload':{'turn_id':'old','model':'wrong'}},
              {'type':'response_item','payload':{'type':'message','role':'user','content':[{'text':'copied history'}]}},
              {'type':'event_msg','payload':{'type':'task_started','turn_id':'new','started_at':1767312000}},
              {'type':'response_item','payload':{'type':'message','role':'user','content':[{'text':'new child task'}]}}]
        child.write_text('\n'.join(json.dumps(dict(r,timestamp='2026-01-02T00:00:01Z')) for r in rows))
        result=m.extract(Path(name)/'project',Path(name)/'codex')
        child_tasks=next(s['tasks'] for s in result['sessions'] if s['id']=='child')
        assert len(child_tasks)==1 and child_tasks[0]['request']=='new child task' and child_tasks[0]['model'] is None
        assert m.scrub({'request':'api_key=secret-with-quote" end','authorization':'secret'})['authorization']=='[REDACTED]'
    print('Session export checks passed')


if __name__ == '__main__': check()
