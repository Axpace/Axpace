"""Parse configuration as data, without resolving URLs or running imported code."""
import json
import re
from pathlib import PurePosixPath
import yaml
from fastapi import HTTPException

LIMIT = 2 * 1024 * 1024
SECRET = re.compile(r'^(?:.*api[_-]?key|(?:access_|refresh_|auth_|bearer_)?token|.*password|.*secret|authorization|cookie|credentials?)$', re.I)
TOKEN = re.compile(r'(?:sk-[\w-]{16,}|gh[pousr]_[\w]{20,}|Bearer\s+\S+)', re.I)

def clean(value, depth=0):
    if depth > 24: raise HTTPException(422, 'Configuration nesting exceeds 24 levels')
    if isinstance(value, dict):
        return {str(k): ({str(name): '[REDACTED]' for name in v} if isinstance(v,dict) else '[REDACTED]') if str(k).lower() in ('env','headers','environment_variables') else '[REDACTED]' if SECRET.search(str(k)) else clean(v, depth+1) for k,v in value.items()}
    if isinstance(value, list): return [clean(v, depth+1) for v in value]
    if isinstance(value, str): return TOKEN.sub('[REDACTED]', value)
    if value is None or isinstance(value, (bool, int, float)): return value
    raise HTTPException(422, 'Configuration must contain JSON-compatible values')

def validate_config(value):
    try:
        if len(json.dumps(value, allow_nan=False).encode()) > LIMIT: raise HTTPException(413, 'Configuration exceeds 2 MiB')
        return clean(value)
    except (ValueError, RecursionError, TypeError): raise HTTPException(422, 'Invalid configuration')

def preview(documents, provider='auto'):
    if not documents or len(documents)>100: raise HTTPException(422, 'Choose 1–100 configuration files')
    if sum(len(d['text'].encode()) for d in documents)>LIMIT: raise HTTPException(413, 'Configuration exceeds 2 MiB')
    configs=[]; skills=[]; warnings=[]
    for doc in documents:
        name=doc['name'].replace('\\','/')
        parts=PurePosixPath(name).parts
        if '..' in parts or name.startswith('/') or any(p.startswith('.env') for p in parts): raise HTTPException(422, 'Unsupported file path')
        text=doc['text'].lstrip('\ufeff').strip()
        try:
            if name.lower().endswith('.json'): obj=json.loads(text)
            elif name.lower().endswith('.md') and text.startswith('---'):
                match=re.match(r'^---\s*\n(.*?)\n---\s*(?:\n|$)(.*)',text,re.S)
                if not match: raise ValueError()
                tokens=list(yaml.scan(match[1]))
                if any(isinstance(t,(yaml.tokens.AliasToken,yaml.tokens.AnchorToken,yaml.tokens.TagToken)) for t in tokens): raise ValueError()
                obj=yaml.safe_load(match[1])
                if not isinstance(obj,dict): raise ValueError()
                if parts[-1].lower()=='skill.md':
                    if not isinstance(obj.get('name'),str) or not isinstance(obj.get('description'),str): raise ValueError()
                    skills.append({'name':obj['name'],'description':obj['description'],'instructions':match[2],'source':name})
                    continue
                obj['system']=match[2]
            else: warnings.append('unsupported_file'); continue
            if not isinstance(obj,dict): raise ValueError()
            for field in ('input','messages','events','output','items'):
                obj.pop(field,None)
            configs.append({'source':name,'config':validate_config(obj)})
        except (ValueError, yaml.YAMLError, RecursionError): raise HTTPException(422, 'Invalid JSON or agent Markdown; YAML aliases and custom tags are unsupported')
    if not configs and not skills: raise HTTPException(422, 'No supported agent configuration or SKILL.md found')
    if len(configs)>1: raise HTTPException(422, 'Import one agent configuration at a time; multiple SKILL.md files are supported')
    skills=validate_config(skills)
    raw=configs[0]['config'] if configs else {}
    agent=raw.get('agent',raw)
    if not isinstance(agent,dict): raise HTTPException(422,'Agent must be an object')
    if configs and not any(k in agent for k in ('model','instructions','system','tools','mcp_servers','skills','multiagent','multi_agent')): raise HTTPException(422,'This JSON is not an agent configuration')
    detected='claude' if any(k in agent for k in ('system','mcp_servers','multiagent')) else 'openai' if configs else 'skills'
    provider=detected if provider=='auto' else provider
    def labels(items):
        if isinstance(items,dict): return list(items)[:40]
        if not isinstance(items,list): return []
        return [str(x.get('name') or x.get('server_label') or x.get('id') or x.get('type') or 'Unnamed')[:180] if isinstance(x,dict) else str(x)[:180] for x in items][:40]
    tools=agent.get('tools',[])
    mcp=agent.get('mcp_servers',[])
    if isinstance(tools,list): mcp=list(mcp if isinstance(mcp,list) else [])+[x for x in tools if isinstance(x,dict) and x.get('type')=='mcp']
    roster=agent.get('multiagent',agent.get('multi_agent',{})) or {}
    original=validate_config({'provider':provider,'documents':configs,'skills':skills})
    if '[REDACTED]' in json.dumps(original): warnings.append('redacted')
    if skills: warnings.append('skill_metadata_only')
    def required(value,path=''):
        if isinstance(value,dict): return [p for k,v in value.items() for p in required(v,f'{path}.{k}' if path else str(k))]
        if isinstance(value,list): return [p for i,v in enumerate(value) for p in required(v,f'{path}[{i}]')]
        return [path] if value=='[REDACTED]' else []
    model=agent.get('model','')
    environment=raw.get('environment',{})
    if not isinstance(environment,dict): environment={}
    inventory={'required_connections':required(original),'provider':provider,'model':str(model.get('id','') if isinstance(model,dict) else model),
               'tools':labels(tools),'mcp':labels(mcp),'skills':labels(agent.get('skills',[]))+labels(environment.get('skills',[]))+labels(skills),
               'plugins':labels(raw.get('environment',{}).get('plugins',[]) if isinstance(raw.get('environment'),dict) else []),
               'agents':labels(roster.get('agents',[]) if isinstance(roster,dict) else []),
               'environment':raw.get('environment',{}),'reasoning':agent.get('reasoning',model if isinstance(model,dict) else {}),
               'output':agent.get('text',{}),'has_instructions':bool(agent.get('instructions') or agent.get('system') or skills)}
    title=agent.get('name') or (skills[0]['name'] if skills else '')
    summary=agent.get('description') or (skills[0]['description'] if skills else '')
    return {'configuration':original,'inventory':inventory,'title':str(title)[:180],'summary':str(summary)[:4000],
            'tools':list(dict.fromkeys(inventory['tools']+inventory['mcp']+inventory['skills']+inventory['plugins']))[:40],
            'roles':inventory['agents'],'warnings':list(dict.fromkeys(warnings))}
