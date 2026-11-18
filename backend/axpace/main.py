import io
import json
import secrets
import time
import zipfile
from collections import defaultdict
from contextlib import asynccontextmanager
from pathlib import Path
from urllib.parse import quote, urlencode

from fastapi import Depends, FastAPI, File, Form, HTTPException, Request, Response, UploadFile
from fastapi.middleware.cors import CORSMiddleware
from fastapi.middleware.trustedhost import TrustedHostMiddleware
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse
from sqlalchemy import select

from . import config, db, schemas as s, service as svc, storage
from .security import (bearer, connection_auth, current_user, decrypt, digest, encrypt,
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
                   allow_methods=['GET','POST','PUT','DELETE'],allow_headers=['Authorization','Content-Type','X-Axpace-Lease'])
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
            'max_file_bytes':config.MAX_FILE,'managed_execution':config.MANAGED_EXECUTION}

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
        return {'environments':[svc.environment_view(r,user['id']) for r in db.rows(conn,db.environments)],
                'profiles':[public_profile(r) for r in db.rows(conn,db.profiles)],
                'products':[db.flatten(r) for r in db.rows(conn,db.products)]}

@app.get(P+'/profiles/{ident}')
def profile(ident:str,user=Depends(current_user)):
    with db.tx() as conn:
        result=public_profile(svc.require(db.one(conn,db.profiles,ident)))
        result['environments']=[svc.environment_view(r,user['id']) for r in db.rows(conn,db.environments,db.environments.c.creator_id==ident)]
        result['products']=[db.flatten(r) for r in db.rows(conn,db.products,db.products.c.creator_id==ident)]
        return result

@app.get(P+'/environments/{ident}')
def environment(ident:str,user=Depends(current_user)):
    with db.tx() as conn:
        row=svc.require(db.one(conn,db.environments,ident))
        return svc.environment_view(row,user['id']) | {'products':[db.flatten(r) for r in db.rows(conn,db.products,db.products.c.environment_id==ident)],
               'creator':public_profile(db.one(conn,db.profiles,row['creator_id']))}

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
            db.change(conn,db.environments,ident,**fields,data=data)
        else: ident=db.add(conn,db.environments,creator_id=user['id'],**fields,data=data)['id']
        return svc.environment_view(db.one(conn,db.environments,ident),user['id'])

@app.post(P+'/environments')
def create_environment(body:s.Environment,user=Depends(current_user)): return save_environment(body,user)
@app.put(P+'/environments/{ident}')
def update_environment(ident:str,body:s.Environment,user=Depends(current_user)): return save_environment(body,user,ident)

@app.get(P+'/products')
def list_products(user=Depends(current_user)):
    with db.tx() as conn: return [db.flatten(r) for r in db.rows(conn,db.products)]

def save_product(body,user,ident=None):
    if body.execution_mode=='openai' and not config.MANAGED_EXECUTION:
        raise HTTPException(409,'Hosted agent execution is unavailable. Choose manual delivery or a connected agent.')
    with db.tx() as conn:
        svc.own(conn,db.environments,body.environment_id,user['id'])
        if body.execution_mode=='openai':
            if not body.agent_id: raise HTTPException(422,'Select an agent')
            svc.own(conn,db.agents,body.agent_id,user['id'])
        if body.execution_mode=='external':
            if not body.connection_id: raise HTTPException(422,'Select a connection')
            connection=svc.own(conn,db.connections,body.connection_id,user['id'])
            if connection['revoked']: raise HTTPException(422,'Connection is revoked')
        data=body.model_dump(exclude={'environment_id'})
        if ident:
            svc.own(conn,db.products,ident,user['id'])
            db.change(conn,db.products,ident,environment_id=body.environment_id,data=data)
        else: ident=db.add(conn,db.products,creator_id=user['id'],environment_id=body.environment_id,data=data)['id']
        return db.flatten(db.one(conn,db.products,ident))

@app.post(P+'/products')
def create_product(body:s.Product,user=Depends(current_user)): return save_product(body,user)
@app.put(P+'/products/{ident}')
def update_product(ident:str,body:s.Product,user=Depends(current_user)): return save_product(body,user,ident)

def agent_view(row):
    config_value=json.loads(decrypt(row['config_cipher']))
    return {k:v for k,v in row.items() if k!='config_cipher'} | {'config':config_value,
        'model':config_value.get('agent',{}).get('model',''), 'instructions':config_value.get('agent',{}).get('instructions','')}

@app.get(P+'/agents')
def list_agents(user=Depends(current_user)):
    with db.tx() as conn: return [agent_view(r) for r in db.rows(conn,db.agents,db.agents.c.creator_id==user['id'])]

@app.get(P+'/agents/schema')
def agent_schema(user=Depends(current_user)):
    if not config.MANAGED_EXECUTION: raise HTTPException(409,'Hosted agent settings are unavailable. Use a connected agent.')
    from .openai_provider import config_schema
    return config_schema()

def save_agent(body,user,ident=None):
    if not config.MANAGED_EXECUTION: raise HTTPException(409,'Hosted agent settings are unavailable. Use a connected agent.')
    from .openai_provider import validate_configuration
    cfg=dict(body.config)
    cfg['agent']={**cfg.get('agent',{}),'model':body.model,'instructions':body.instructions}
    cfg.setdefault('environment',{'type':'openai_hosted'})
    try: validate_configuration(cfg)
    except ValueError as e: raise HTTPException(422,str(e))
    fields={'name':body.name,'config_cipher':encrypt(json.dumps(cfg))}
    with db.tx() as conn:
        if ident:
            svc.own(conn,db.agents,ident,user['id'])
            db.change(conn,db.agents,ident,**fields)
        else: ident=db.add(conn,db.agents,creator_id=user['id'],**fields)['id']
        return agent_view(db.one(conn,db.agents,ident))

@app.post(P+'/agents')
def create_agent(body:s.Agent,user=Depends(current_user)): return save_agent(body,user)
@app.put(P+'/agents/{ident}')
def update_agent(ident:str,body:s.Agent,user=Depends(current_user)): return save_agent(body,user,ident)

@app.get(P+'/credentials/openai')
def key_status(user=Depends(current_user)):
    with db.tx() as conn:
        result=db.rows(conn,db.credentials,db.credentials.c.creator_id==user['id'])
        return {'configured':bool(result),'updated_at':result[0]['updated_at'] if result else None}

@app.put(P+'/credentials/openai')
def save_key(body:s.Credential,user=Depends(current_user)):
    with db.tx() as conn:
        conn.execute(db.credentials.delete().where(db.credentials.c.creator_id==user['id']))
        conn.execute(db.credentials.insert().values(creator_id=user['id'],cipher=encrypt(body.api_key),updated_at=db.now()))
    return {'configured':True}

@app.delete(P+'/credentials/openai')
def delete_key(user=Depends(current_user)):
    with db.tx() as conn: conn.execute(db.credentials.delete().where(db.credentials.c.creator_id==user['id']))
    return {'configured':False}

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
        for run in db.rows(conn,db.runs,db.runs.c.connection_id==ident,db.runs.c.status.in_(svc.ACTIVE)):
            db.change(conn,db.runs,run['id'],status='unknown',data={**run['data'],'error':'Connection revoked; verify remote execution before retrying'})
            svc.status(conn,db.one(conn,db.orders,run['order_id']),'unknown')
    return {'ok':True}

@app.get(P+'/orders')
def list_orders(user=Depends(current_user)):
    with db.tx() as conn:
        result=db.rows(conn,db.orders,(db.orders.c.buyer_id==user['id']) | (db.orders.c.creator_id==user['id']))
        return [svc.safe_order(conn,r,user['id']) for r in sorted(result,key=lambda x:x['created_at'],reverse=True)]

@app.post(P+'/orders')
def create_order(body:s.NewOrder,user=Depends(current_user)):
    with db.tx() as conn:
        db.lock_creator(conn,user['id'])
        existing=db.rows(conn,db.orders,db.orders.c.buyer_id==user['id'],db.orders.c.idempotency_key==body.idempotency_key)
        if existing:
            order=existing[0]
            if order['product_snapshot']['id']!=body.product_id or order['brief']!=body.brief or order['input_file_ids']!=body.input_file_ids:
                raise HTTPException(409,'Idempotency key reused with different order')
            return svc.safe_order(conn,order,user['id'])
        product=db.flatten(svc.require(db.one(conn,db.products,body.product_id)))
        if product['execution_mode']=='openai' and not config.MANAGED_EXECUTION:
            raise HTTPException(409,'This service requires a hosted agent executor which is currently unavailable')
        if product['creator_id']==user['id']: raise HTTPException(422,'Use a buyer account to order your own service')
        svc.validate_files(conn,body.input_file_ids,user['id'])
        execution={}
        if product['execution_mode']=='openai':
            agent=svc.own(conn,db.agents,product['agent_id'],product['creator_id'])
            execution=json.loads(decrypt(agent['config_cipher']))
            if any(db.one(conn,db.files,i)['size']>50*1024*1024 for i in body.input_file_ids):
                raise HTTPException(422,'OpenAI input files are limited to 50 MiB each')
            if body.input_file_ids and execution.get('environment',{}).get('type')!='openai_hosted':
                raise HTTPException(422,'Order attachments need an OpenAI-hosted environment; self-hosted agents use their own filesystem')
            if not db.rows(conn,db.credentials,db.credentials.c.creator_id==product['creator_id']):
                raise HTTPException(409,'Creator must connect an OpenAI API key before accepting orders')
        if product['execution_mode']=='external':
            connection=svc.own(conn,db.connections,product['connection_id'],product['creator_id'])
            if connection['revoked']: raise HTTPException(409,'Connection is revoked')
        order=db.add(conn,db.orders,creator_id=product['creator_id'],buyer_id=user['id'],brief=body.brief,
                     status='pending' if product['execution_mode']=='manual' else 'queued',product_snapshot=product,
                     execution_cipher=encrypt(json.dumps(execution)),input_file_ids=body.input_file_ids,
                     revision_count=0,idempotency_key=body.idempotency_key,updated_at=db.now())
        for ident in body.input_file_ids: db.change(conn,db.files,ident,order_id=order['id'])
        svc.note(conn,order['id'],user['id'],'ordered')
        return svc.safe_order(conn,order,user['id'])

@app.get(P+'/orders/{ident}')
def get_order(ident:str,user=Depends(current_user)):
    with db.tx() as conn: return svc.safe_order(conn,svc.participant(conn,ident,user['id']),user['id'])

@app.post(P+'/orders/{ident}/actions')
async def action(ident:str,body:s.Action,user=Depends(current_user)):
    remote=None
    with db.tx() as conn:
        order=svc.participant(conn,ident,user['id'])
        if not config.MANAGED_EXECUTION and order['product_snapshot']['execution_mode']=='openai' and body.action in ('revise','retry','input','tool_result','approval','reconcile'):
            raise HTTPException(409,'Hosted agent execution is currently unavailable')
        db.lock_creator(conn,order['creator_id'])
        order=svc.participant(conn,ident,user['id'])
        creator=user['id']==order['creator_id']
        if body.action in ('start','submit','approve','retry','input','tool_result','approval','reconcile','cancelled') and not creator: raise HTTPException(403,'Creator action required')
        if body.action in ('revise','complete') and creator: raise HTTPException(403,'Buyer action required')
        if body.action=='start':
            if order['status']!='pending' or order['product_snapshot']['execution_mode']!='manual': raise HTTPException(409,'Order cannot be started')
            svc.status(conn,order,'running')
        elif body.action=='submit':
            if order['product_snapshot']['execution_mode']!='manual': raise HTTPException(409,'Use agent result submission')
            svc.deliver(conn,order,body.text,body.file_ids,body.submission_id or db.uid())
        elif body.action=='approve':
            if order['status']!='review': raise HTTPException(409,'Nothing to review')
            delivery=sorted(db.rows(conn,db.deliveries,db.deliveries.c.order_id==ident),key=lambda x:x['created_at'])[-1]
            if body.text: db.change(conn,db.deliveries,delivery['id'],text=body.text)
            db.change(conn,db.deliveries,delivery['id'],published=True)
            svc.status(conn,order,'delivered')
        elif body.action=='complete':
            if order['status']!='delivered': raise HTTPException(409,'No delivery to complete')
            svc.status(conn,order,'completed')
        elif body.action=='revise':
            if order['status']!='delivered' or order['revision_count']>=order['product_snapshot']['revision_limit']:
                raise HTTPException(409,'No revision remaining or delivery not ready')
            if not body.text.strip(): raise HTTPException(422,'Describe the requested revision')
            db.change(conn,db.orders,ident,revision_count=order['revision_count']+1)
            svc.status(conn,order,'pending' if order['product_snapshot']['execution_mode']=='manual' else 'queued')
        elif body.action=='retry':
            if order['status']!='failed': raise HTTPException(409,'Only confirmed failed executions can be retried')
            svc.status(conn,order,'queued')
        elif body.action=='cancel':
            if order['status'] in ('completed','cancelled','delivered','review'): raise HTTPException(409,'Cannot cancel a finished delivery')
            run=svc.latest_run(conn,ident)
            if run and run['status'] in svc.ACTIVE:
                db.change(conn,db.runs,run['id'],status='cancel_requested')
                svc.status(conn,order,'cancel_requested')
            elif order['status'] in ('running','cancel_requested') and order['product_snapshot']['execution_mode']=='manual':
                svc.status(conn,order,'cancel_requested')
            else: svc.status(conn,order,'cancelled')
        elif body.action=='cancelled':
            if order['product_snapshot']['execution_mode']!='manual' or order['status']!='cancel_requested':
                raise HTTPException(409,'No manual cancellation to confirm')
            svc.status(conn,order,'cancelled')
        elif body.action in ('input','tool_result','approval','reconcile'):
            if order['product_snapshot']['execution_mode']!='openai':
                raise HTTPException(409,'This order does not use an OpenAI session')
            run=svc.latest_run(conn,ident)
            if not run or (not run['session_id'] and body.action!='reconcile') or order['status'] not in ('running','needs_input','unknown','cancel_requested'):
                raise HTTPException(409,'No active OpenAI session')
            key=svc.require(next(iter(db.rows(conn,db.credentials,db.credentials.c.creator_id==user['id'])),None))
            remote=(decrypt(key['cipher']),run)
        if not remote: svc.note(conn,ident,user['id'],body.action,body.text if body.action=='revise' else '')
    if remote:
        from .openai_provider import OpenAIProvider, safe_error
        from .worker import reconcile, remote_action
        key,run=remote
        provider=OpenAIProvider(key)
        try:
            if body.action=='reconcile': await reconcile(run,provider)
            else: await remote_action(run,provider,body)
        except HTTPException: raise
        except Exception as exc: raise HTTPException(502,safe_error(exc))
        finally: await provider.close()
    return get_order(ident,user)

async def save_file(upload,owner_id,order_id=None,run_id=None):
    name=Path((upload.filename or 'file').replace('\\','/')).name[:240]
    if not name or any(ord(c)<32 for c in name): raise HTTPException(422,'Invalid filename')
    data=await upload.read(config.MAX_FILE+1)
    if len(data)>config.MAX_FILE: raise HTTPException(413,'File exceeds configured upload limit')
    object_key=owner_id+'/'+db.uid()
    storage.put(object_key,data)
    try:
        with db.tx() as conn: result=db.add(conn,db.files,owner_id=owner_id,order_id=order_id,run_id=run_id,name=name,object_key=object_key,size=len(data))
    except BaseException:
        storage.remove(object_key)
        raise
    return {k:v for k,v in result.items() if k!='object_key'}

@app.post(P+'/files')
async def upload_file(file:UploadFile=File(...),order_id:str|None=Form(None),user=Depends(current_user)):
    if order_id:
        with db.tx() as conn:
            order=svc.participant(conn,order_id,user['id'])
            if user['id']!=order['creator_id'] or order['status'] not in ('running','review','needs_input'):
                raise HTTPException(409,'Upload inputs before ordering; only creator can upload active delivery files')
    return await save_file(file,user['id'],order_id)

def download_response(f):
    try: content=storage.get(f['object_key'])
    except FileNotFoundError: raise HTTPException(404,'File missing')
    return Response(content,media_type='application/octet-stream',headers={
        'Content-Disposition':"attachment; filename*=UTF-8''"+quote(f['name']),
        'Content-Security-Policy':"default-src 'none'; sandbox"})

@app.get(P+'/files/{ident}/download')
def download(ident:str,user=Depends(current_user)):
    with db.tx() as conn:
        f=svc.require(db.one(conn,db.files,ident))
        if not svc.can_download(conn,f,user['id']): raise HTTPException(404,'File not found')
    return download_response(f)

@app.get(P+'/skills/axpace-connect.zip')
def skill_zip(user=Depends(current_user)):
    if config.SKILL_ARCHIVE is not None:
        return Response(config.SKILL_ARCHIVE,media_type='application/zip',headers={'Content-Disposition':'attachment; filename=axpace-connect.zip'})
    folder=config.ROOT/'skills'/'axpace-connect'
    buffer=io.BytesIO()
    with zipfile.ZipFile(buffer,'w',zipfile.ZIP_DEFLATED) as archive:
        for path in folder.rglob('*'):
            if path.is_file() and not any(p.startswith('.') or p=='__pycache__' for p in path.relative_to(folder).parts):
                archive.write(path,str(Path('axpace-connect')/path.relative_to(folder)))
    return Response(buffer.getvalue(),media_type='application/zip',headers={'Content-Disposition':'attachment; filename=axpace-connect.zip'})

CP=P+'/connector'
@app.get(CP+'/identity')
def connector_identity(connection=Depends(connection_auth)):
    return {'connection_id':connection['id'],'creator_id':connection['creator_id'],'name':connection['name'],'max_file_bytes':config.MAX_FILE}

@app.get(CP+'/jobs')
def connector_jobs(connection=Depends(connection_auth)):
    with db.tx() as conn:
        result=db.rows(conn,db.orders,db.orders.c.creator_id==connection['creator_id'],db.orders.c.status=='queued')
        return [svc.safe_order(conn,r,connection['creator_id'],True) for r in result if r['product_snapshot'].get('connection_id')==connection['id']]

def connection_order(conn,ident,connection):
    current=svc.require(db.one(conn,db.connections,connection['id']))
    if current['revoked']: raise HTTPException(401,'Connection was revoked')
    order=svc.require(db.one(conn,db.orders,ident))
    if order['creator_id']!=connection['creator_id'] or order['product_snapshot'].get('connection_id')!=connection['id']:
        raise HTTPException(404,'Job not found')
    return order

def lease(conn,order,connection,request,run_id=None):
    run=svc.latest_run(conn,order['id'])
    if not run or (run_id and run['id']!=run_id) or run['connection_id']!=connection['id']:
        raise HTTPException(409,'Run does not match the current job')
    import hmac
    if not run['lease_hash'] or not hmac.compare_digest(run['lease_hash'],digest(request.headers.get('x-axpace-lease',''))):
        raise HTTPException(403,'Valid job lease required')
    return run

@app.post(CP+'/jobs/{ident}/claim')
def connector_claim(ident:str,body:s.Claim,connection=Depends(connection_auth)):
    with db.tx() as conn:
        db.lock_creator(conn,connection['creator_id'])
        order=connection_order(conn,ident,connection)
        old=db.rows(conn,db.runs,db.runs.c.order_id==ident,db.runs.c.claim_id==body.claim_id)
        if old:
            run=old[0]
            if run['connection_id']!=connection['id']: raise HTTPException(409,'Claim ID mismatch')
            token=decrypt(run['lease_cipher'])
        else:
            if order['status']!='queued': raise HTTPException(409,'Job is not available')
            token=secrets.token_urlsafe(48)
            run=svc.start_run(conn,order,connection_id=connection['id'],claim_id=body.claim_id,lease_hash=digest(token),lease_cipher=encrypt(token))
            db.change(conn,db.runs,run['id'],status='running',last_seen_at=db.now())
            run['status']='running'
        return {'order':svc.safe_order(conn,order,connection['creator_id'],True),
                'run':{k:v for k,v in run.items() if k not in ('lease_hash','lease_cipher')},'lease_token':token}

@app.post(CP+'/jobs/{ident}/heartbeat')
def connector_heartbeat(ident:str,body:s.Report,request:Request,connection=Depends(connection_auth)):
    with db.tx() as conn:
        order=connection_order(conn,ident,connection)
        run=lease(conn,order,connection,request,body.run_id)
        if run['status'] in svc.TERMINAL: return {'cancel_requested':False,'status':run['status']}
        data={**run['data'],'progress':body.progress}
        if run['status']=='unknown' and order['status']=='unknown':
            data['error']=None
            db.change(conn,db.runs,run['id'],status='running')
            svc.status(conn,order,'running')
        db.change(conn,db.runs,run['id'],last_seen_at=db.now(),data=data)
        return {'cancel_requested':order['status']=='cancel_requested','status':order['status']}

@app.post(CP+'/jobs/{ident}/result')
def connector_result(ident:str,body:s.Report,request:Request,connection=Depends(connection_auth)):
    if not body.submission_id: raise HTTPException(422,'submission_id is required')
    with db.tx() as conn:
        db.lock_creator(conn,connection['creator_id'])
        order=connection_order(conn,ident,connection)
        run=lease(conn,order,connection,request,body.run_id)
        return svc.deliver(conn,order,body.text,body.file_ids,body.submission_id,run['id'])

@app.post(CP+'/jobs/{ident}/cancelled')
def connector_cancelled(ident:str,body:s.Report,request:Request,connection=Depends(connection_auth)):
    with db.tx() as conn:
        order=connection_order(conn,ident,connection); run=lease(conn,order,connection,request,body.run_id)
        if order['status']=='cancelled' and run['status']=='cancelled': return {'status':'cancelled'}
        if order['status']!='cancel_requested': raise HTTPException(409,'Cancellation was not requested')
        db.change(conn,db.runs,run['id'],status='cancelled',finished_at=db.now())
        svc.status(conn,order,'cancelled'); svc.note(conn,ident,connection['creator_id'],'cancelled')
        return {'status':'cancelled'}

@app.post(CP+'/jobs/{ident}/failed')
def connector_failed(ident:str,body:s.Report,request:Request,connection=Depends(connection_auth)):
    with db.tx() as conn:
        order=connection_order(conn,ident,connection); run=lease(conn,order,connection,request,body.run_id)
        if run['status']=='failed': return {'status':'failed'}
        if run['status'] not in svc.ACTIVE: raise HTTPException(409,'Run already ended')
        db.change(conn,db.runs,run['id'],status='failed',finished_at=db.now(),data={**run['data'],'error':body.error})
        svc.status(conn,order,'failed'); svc.note(conn,ident,connection['creator_id'],'failed')
        return {'status':'failed'}

@app.post(CP+'/files')
async def connector_upload(request:Request,file:UploadFile=File(...),order_id:str=Form(...),run_id:str=Form(...),connection=Depends(connection_auth)):
    with db.tx() as conn:
        order=connection_order(conn,order_id,connection); run=lease(conn,order,connection,request,run_id)
        if run['status'] not in ('running','needs_input'): raise HTTPException(409,'Run is not accepting uploads')
    return await save_file(file,connection['creator_id'],order_id,run_id)

@app.get(CP+'/jobs/{ident}/files/{file_id}')
def connector_download(ident:str,file_id:str,request:Request,connection=Depends(connection_auth)):
    with db.tx() as conn:
        order=connection_order(conn,ident,connection); lease(conn,order,connection,request)
        if file_id not in (order['input_file_ids'] or []): raise HTTPException(404,'Input file not found')
        f=svc.require(db.one(conn,db.files,file_id))
    return download_response(f)

@app.post(P+'/configuration-imports/preview')
def preview_configuration(body:s.ImportConfiguration,user=Depends(current_user)):
    from .imports import preview
    return preview([d.model_dump() for d in body.documents],body.provider)
