import io
import json
import secrets
import time
import zipfile
from collections import defaultdict
from contextlib import asynccontextmanager
from pathlib import Path
from urllib.parse import urlencode

from fastapi import Depends, FastAPI, HTTPException, Request, Response
from fastapi.middleware.cors import CORSMiddleware
from fastapi.middleware.trustedhost import TrustedHostMiddleware
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse

from . import config, db, schemas as s, service as svc
from .security import (bearer, connection_auth, current_user, digest, encrypt,
                       issue_session, password_matches, public_profile, supabase_auth, ensure_profile)

@asynccontextmanager
async def lifespan(app):
    if config.MODE=='local' and db.engine: db.meta.create_all(db.engine)
    yield

app = FastAPI(title='Axpace API', version='0.1.0', lifespan=lifespan)

@app.exception_handler(RequestValidationError)
async def invalid_request(request,exc):
    # Never echo submitted credentials or private configurations in validation errors.
    return JSONResponse(status_code=422,content={'detail':[{'loc':list(e['loc']),'msg':e['msg'],'type':e['type']} for e in exc.errors()]})
app.add_middleware(CORSMiddleware,allow_origins=config.ORIGINS,allow_credentials=True,
                   allow_methods=['GET','POST','PUT','DELETE'],allow_headers=['Authorization','Content-Type'])
if config.MODE=='local': app.add_middleware(TrustedHostMiddleware,allowed_hosts=['localhost','127.0.0.1','testserver'])

@app.middleware('http')
async def boundaries(request,call_next):
    origin=request.headers.get('origin')
    if request.method not in ('GET','HEAD','OPTIONS') and origin and origin not in config.ORIGINS:
        return Response('Origin not allowed',status_code=403)
    if config.MODE=='local' and request.client and request.client.host not in ('127.0.0.1','::1','testclient'):
        return Response('Local test mode accepts loopback connections only',status_code=403)
    response=await call_next(request)
    response.headers['Cache-Control']='no-store'
    response.headers['X-Content-Type-Options']='nosniff'
    response.headers['Referrer-Policy']='no-referrer'
    return response

P='/api/v1'

def registration_origin(request):
    if config.MODE != 'supabase': raise HTTPException(400, 'Registration requires Supabase')
    origin = request.headers.get('origin')
    if not origin or origin not in config.ORIGINS: raise HTTPException(403, 'Origin not allowed')
    # ponytail: per-worker burst limit; Supabase enforces the shared Auth/email limits.
    ip = 'registration:' + request.client.host
    now = time.monotonic()
    attempts[ip] = [t for t in attempts[ip] if t > now - 300]
    if len(attempts[ip]) >= 3: raise HTTPException(429, 'Too many attempts; try again in five minutes')
    attempts[ip].append(now)
    return origin

@app.post(P+'/auth/signup')
def signup(body:s.Signup, request:Request):
    origin = registration_origin(request)
    supabase_auth('signup?' + urlencode({'redirect_to':origin+'/auth/confirm'}),
                  {'email':body.email.lower().strip(), 'password':body.password,
                   'data':{'display_name':body.display_name}}, hide_existing=True)
    return {'ok':True}

@app.post(P+'/auth/resend')
def resend_confirmation(body:s.Recovery, request:Request):
    origin = registration_origin(request)
    supabase_auth('resend?' + urlencode({'redirect_to':origin+'/auth/confirm'}),
                  {'type':'signup', 'email':body.email.lower().strip()}, hide_existing=True)
    return {'ok':True}

@app.post(P+'/auth/recover')
def recover_password(body:s.Recovery,request:Request):
    if config.MODE!='supabase': raise HTTPException(400,'Password recovery requires Supabase')
    origin=request.headers.get('origin')
    if not origin or origin not in config.ORIGINS: raise HTTPException(403,'Origin not allowed')
    ip='recover:'+request.client.host
    attempts[ip]=[t for t in attempts[ip] if t>time.monotonic()-300]
    if len(attempts[ip])>=3: raise HTTPException(429,'Too many attempts; try again in five minutes')
    attempts[ip].append(time.monotonic())
    supabase_auth('recover?'+urlencode({'redirect_to':origin+'/auth/password'}),{'email':body.email.lower().strip()})
    return {'ok':True}

@app.post(P+'/auth/verify-link')
def verify_link(body:s.VerifyLink):
    if config.MODE!='supabase': raise HTTPException(400,'Email links require Supabase')
    auth=supabase_auth('verify',body.model_dump())
    with db.tx() as conn:
        ensure_profile(conn,auth['user'])
    return {'access_token':auth['access_token']}

@app.put(P+'/auth/password')
def update_password(body:s.Password,request:Request,response:Response,user=Depends(current_user)):
    if config.MODE!='supabase': raise HTTPException(400,'Password recovery requires Supabase')
    supabase_auth('user',{'password':body.password},bearer(request),method='PUT')
    response.delete_cookie('axpace_refresh',path=P+'/auth')
    return {'ok':True}

@app.get(P+'/health')
def health():
    return {'configured':db.engine is not None,'mode':config.MODE,'cloud_status':'deferred' if config.MODE=='local' else 'configured',
            'max_file_bytes':config.MAX_FILE}

attempts=defaultdict(list)
def cookie(response,value):
    response.set_cookie('axpace_refresh',value,max_age=86400,httponly=True,samesite='strict',secure=config.MODE!='local',path=P+'/auth')

@app.post(P+'/auth/login')
def login(body:s.Login,request:Request,response:Response):
    if not db.engine: raise HTTPException(503,'Configure Axpace first')
    ip=request.client.host
    attempts[ip]=[t for t in attempts[ip] if t>time.monotonic()-60]
    if len(attempts[ip])>=10: raise HTTPException(429,'Too many attempts; try again in one minute')
    attempts[ip].append(time.monotonic())
    with db.tx() as conn:
        users=db.rows(conn,db.profiles,db.profiles.c.email==body.email.lower().strip())
        if config.MODE=='local':
            if not users or not password_matches(body.password,users[0]['password_hash']): raise HTTPException(401,'Invalid email or password')
            access,refresh=issue_session(conn,users[0]['id'])
        else:
            auth=supabase_auth('token?grant_type=password',{'email':body.email,'password':body.password})
            users = [ensure_profile(conn,auth['user'])]
            access,refresh=auth['access_token'],auth['refresh_token']
        cookie(response,refresh)
        return {'access_token':access,'user':public_profile(users[0],True)}

@app.post(P+'/auth/refresh')
def refresh(request:Request,response:Response):
    token=request.cookies.get('axpace_refresh')
    if not token: raise HTTPException(401,'Sign in required')
    with db.tx() as conn:
        if config.MODE=='local':
            matches=db.rows(conn,db.sessions,db.sessions.c.refresh_hash==digest(token),db.sessions.c.refresh_expires_at>time.time())
            if not matches: raise HTTPException(401,'Sign in required')
            old=matches[0]
            conn.execute(db.sessions.delete().where(db.sessions.c.id==old['id']))
            access,new_refresh=issue_session(conn,old['user_id'])
            user=db.one(conn,db.profiles,old['user_id'])
        else:
            auth=supabase_auth('token?grant_type=refresh_token',{'refresh_token':token})
            access,new_refresh=auth['access_token'],auth['refresh_token']
            user=ensure_profile(conn,auth['user'])
        cookie(response,new_refresh)
        return {'access_token':access,'user':public_profile(user,True)}

@app.post(P+'/auth/logout')
def logout(request:Request,response:Response,user=Depends(current_user)):
    if config.MODE=='local':
        with db.tx() as conn: conn.execute(db.sessions.delete().where(db.sessions.c.user_id==user['id']))
    else: supabase_auth('logout?scope=local',{},bearer(request))
    response.delete_cookie('axpace_refresh',path=P+'/auth')
    return {'ok':True}

@app.get(P+'/me')
def me(user=Depends(current_user)): return user

@app.get(P+'/catalog')
def catalog(user=Depends(current_user)):
    with db.tx() as conn:
        return {'environments':[svc.environment_view(r,user['id']) for r in db.rows(conn,db.environments) if svc.visible(r,user['id'],listed=True)],
                'profiles':[public_profile(r) for r in db.rows(conn,db.profiles)]}

@app.get(P+'/environments/{ident}')
def environment(ident:str,user=Depends(current_user)):
    with db.tx() as conn:
        row=svc.require(db.one(conn,db.environments,ident))
        if not svc.visible(row,user['id']): raise HTTPException(404,'Not found')
        return svc.environment_view(row,user['id'],include_harness=True) | {'creator':public_profile(db.one(conn,db.profiles,row['creator_id']))}

def save_environment(body,user,ident=None):
    data=body.model_dump()
    original=data.pop('configuration',None)
    if original is not None:
        from .imports import validate_config
        data['configuration_cipher']=encrypt(json.dumps(validate_config(original)))
    fields={k:data.pop(k) for k in ('title','summary','category')}
    with db.tx() as conn:
        if ident:
            previous=svc.own(conn,db.environments,ident,user['id'])
            if 'configuration' not in body.model_fields_set and previous['data'].get('configuration_cipher'):
                data['configuration_cipher']=previous['data']['configuration_cipher']
            for kept in ('harness','harness_cipher','agent','tags'):
                if kept in previous['data']: data[kept]=previous['data'][kept]
            db.change(conn,db.environments,ident,**fields,data=data)
        else: ident=db.add(conn,db.environments,creator_id=user['id'],**fields,data=data)['id']
        return svc.environment_view(db.one(conn,db.environments,ident),user['id'])

@app.put(P+'/environments/{ident}')
def update_environment(ident:str,body:s.Environment,user=Depends(current_user)): return save_environment(body,user,ident)

def save_harness(body,creator_id,ident=None):
    """Create or replace a harness bundle. Each replacement increments its version; files are never merged."""
    from . import harness
    bundle,listing,warnings=harness.validate(body.document,[f.model_dump() for f in body.files])
    fields={'title':body.title or listing['title'],'summary':body.summary or listing['summary'],'category':body.category or listing['category']}
    if not fields['title'] or not fields['summary']:
        raise HTTPException(422,'Add name and description to the HARNESS.md frontmatter')
    with db.tx() as conn:
        previous=svc.own(conn,db.environments,ident,creator_id) if ident else None
        version=(previous['data'].get('harness',{}).get('version',0) if previous else 0)+1
        bundle|={'version':version,'updated_at':db.now()}
        data={**(previous['data'] if previous else {'cover_color':'#e9efff'}),
              **{k:listing[k] for k in ('tools','roles','steps','use_cases','tags','agent')},
              'public_fields':['tools','roles','steps','use_cases'],'visibility':body.visibility,
              'harness':harness.manifest(bundle),'harness_cipher':encrypt(json.dumps(bundle))}
        if previous: db.change(conn,db.environments,ident,**fields,data=data)
        else: ident=db.add(conn,db.environments,creator_id=creator_id,**fields,data=data)['id']
        return svc.environment_view(db.one(conn,db.environments,ident),creator_id) | {'warnings':warnings}

def read_harness(ident,user_id):
    with db.tx() as conn:
        row=svc.require(db.one(conn,db.environments,ident))
        if not svc.visible(row,user_id) or not row['data'].get('harness_cipher'): raise HTTPException(404,'Harness not found')
        return svc.environment_view(row,user_id,include_harness=True)

@app.delete(P+'/environments/{ident}')
def delete_environment(ident:str,user=Depends(current_user)):
    with db.tx() as conn:
        svc.own(conn,db.environments,ident,user['id'])
        conn.execute(db.environments.delete().where(db.environments.c.id==ident))
    return {'ok':True}

@app.get(P+'/connections')
def list_connections(user=Depends(current_user)):
    with db.tx() as conn:
        return [{k:v for k,v in r.items() if k!='token_hash'} for r in db.rows(conn,db.connections,db.connections.c.creator_id==user['id'])]

@app.post(P+'/connections')
def create_connection(body:s.Connection,user=Depends(current_user)):
    token=secrets.token_urlsafe(48)
    with db.tx() as conn: row=db.add(conn,db.connections,creator_id=user['id'],name=body.name,token_hash=digest(token),revoked=False)
    return {k:v for k,v in row.items() if k!='token_hash'} | {'token':token}

@app.delete(P+'/connections/{ident}')
def revoke_connection(ident:str,user=Depends(current_user)):
    with db.tx() as conn:
        svc.own(conn,db.connections,ident,user['id'])
        db.change(conn,db.connections,ident,revoked=True)
    return {'ok':True}

@app.get(P+'/skills/{name}.zip')
def skill_zip(name:str,user=Depends(current_user)):
    if name not in config.SKILLS: raise HTTPException(404,'Skill not found')
    headers={'Content-Disposition':f'attachment; filename={name}.zip'}
    if config.SKILL_ARCHIVES is not None: return Response(config.SKILL_ARCHIVES[name],media_type='application/zip',headers=headers)
    folder=config.ROOT/'skills'/name
    buffer=io.BytesIO()
    with zipfile.ZipFile(buffer,'w',zipfile.ZIP_DEFLATED) as archive:
        for path in sorted(folder.rglob('*')):
            if path.is_file() and not any(p.startswith('.') or p=='__pycache__' for p in path.relative_to(folder).parts):
                archive.write(path,str(Path(name)/path.relative_to(folder)))
    return Response(buffer.getvalue(),media_type='application/zip',headers=headers)

CP=P+'/connector'
@app.get(CP+'/harnesses')
def connector_harnesses(mine:bool=False,connection=Depends(connection_auth)):
    with db.tx() as conn:
        rows=db.rows(conn,db.environments,db.environments.c.creator_id==connection['creator_id']) if mine else \
             [r for r in db.rows(conn,db.environments) if svc.visible(r,connection['creator_id'],listed=True)]
        return [svc.environment_view(r,connection['creator_id']) for r in rows if r['data'].get('harness_cipher')]
@app.post(CP+'/harnesses')
def connector_publish_harness(body:s.Harness,connection=Depends(connection_auth)): return save_harness(body,connection['creator_id'])
@app.put(CP+'/harnesses/{ident}')
def connector_update_harness(ident:str,body:s.Harness,connection=Depends(connection_auth)): return save_harness(body,connection['creator_id'],ident)
@app.get(CP+'/harnesses/{ident}')
def connector_read_harness(ident:str,connection=Depends(connection_auth)): return read_harness(ident,connection['creator_id'])
