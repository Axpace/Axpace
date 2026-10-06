"""Explicit local-only demo provisioning; generated passwords stay in .local/."""
import json
import os
import secrets

from . import config, db
from .security import password_hash, encrypt


def seed():
    if config.MODE!='local': raise RuntimeError('This seed is only for AXPACE_MODE=local')
    db.meta.create_all(db.engine)
    with db.tx() as conn:
        if db.rows(conn,db.profiles):
            print('Local accounts already exist; see .local/demo-accounts.json')
            return
        accounts=[]
        names=[('buyer@axpace.local','Alex Kim','새로운 AI 작업 방식을 찾고 있습니다.'),
               ('creator@axpace.local','Jin Park','리서치에서 결과물까지, 작동하는 AI 워크플로를 만듭니다.'),
               ('studio@axpace.local','Studio Orbit','작은 팀을 위한 콘텐츠와 브랜드 시스템.'),
               ('builder@axpace.local','Min Lee','반복되는 작업을 코드와 에이전트로 바꿉니다.')]
        users=[]
        for email,name,bio in names:
            password=secrets.token_urlsafe(14)
            user=db.add(conn,db.profiles,email=email,display_name=name,bio=bio,password_hash=password_hash(password))
            users.append(user)
            accounts.append({'email':email,'password':password,'display_name':name})
        configs=[
            ('Deep research desk','질문 하나를 검증 가능한 리서치 노트로.', 'Research',['OpenAI Agents','Web search','Notion'],['Researcher','Fact checker','Editor'],['질문과 조사 범위를 정합니다','출처를 교차 검증합니다','의사결정에 필요한 노트로 정리합니다'],['새로운 시장 진입 전 조사','경쟁 서비스 기능 비교'],'#eaf0ff',1,'경쟁사 리서치 브리프',75),
            ('Content operating system','하나의 아이디어에서 일주일의 콘텐츠까지.','Content',['Claude','Figma','Buffer'],['Strategist','Writer','Reviewer'],['브랜드 관점과 독자를 정의합니다','채널별 초안을 만듭니다','사람이 문장과 톤을 검수합니다'],['SNS 콘텐츠 시리즈','뉴스레터 초안'],'#fff1e7',2,'브랜드 콘텐츠 5편',120),
            ('Build, review, ship','구현과 검토를 나눠 더 믿을 수 있는 코드.','Development',['Codex','GitHub','Playwright'],['Builder','Code reviewer','QA'],['요구사항을 작은 작업으로 나눕니다','코드를 구현하고 테스트합니다','변경 내용과 실행 방법을 전달합니다'],['작은 기능 개발','버그 재현과 수정'],'#e6f3ed',3,'코드 리뷰 리포트',95),
            ('The weekly signal','흩어진 정보를 읽고, 놓치지 않을 신호를 찾습니다.','Research',['OpenAI Agents','RSS','Sheets'],['Collector','Analyst'],['관심 주제의 자료를 모읍니다','변화와 패턴을 비교합니다','주간 보고서를 작성합니다'],['업계 동향 모니터링','주간 뉴스 요약'],'#edf0fa',1,'주간 트렌드 리포트',45),
            ('Brand voice studio','브랜드의 목소리가 모든 채널에서 일관되도록.','Design',['Figma','ChatGPT','Brand guidelines'],['Brand designer','Copy editor'],['브랜드 자료를 읽습니다','톤과 표현 규칙을 정리합니다','실제 문장에 적용합니다'],['브랜드 보이스 정리','제품 메시지 검토'],'#f4eafb',2,'브랜드 보이스 가이드',180),
            ('Less busy work','매주 반복되는 일을 재현 가능한 흐름으로.','Automation',['Python','MCP','Google Sheets'],['Planner','Automation agent'],['반복 업무를 관찰합니다','입력과 출력 규격을 정의합니다','자동화 코드와 사용법을 전달합니다'],['CSV 정리','반복 보고서 생성'],'#e8f4f5',3,'데이터 정리 스크립트',65),
        ]
        for title,summary,category,tools,roles,steps,cases,color,index,product_title,price in configs:
            creator=users[index]
            env=db.add(conn,db.environments,creator_id=creator['id'],title=title,summary=summary,category=category,
                       data={'tools':tools,'roles':roles,'steps':steps,'use_cases':cases,
                             'public_fields':['tools','roles','steps','use_cases'],'cover_color':color})
            agent=db.add(conn,db.agents,creator_id=creator['id'],name=title,
                config_cipher=encrypt(json.dumps({'agent':{'model':'gpt-6-astra','instructions':'Complete the agreed task. Verify sources and produced files. Keep credentials private. Write deliverable files under /workspace/outputs.'},'environment':{'type':'openai_hosted'}})))
            db.add(conn,db.products,creator_id=creator['id'],environment_id=env['id'],data={
                'title':product_title,'description':summary+' 요청에 맞는 결과물과 사용한 방법을 함께 전달합니다.',
                'price_usd':price,'delivery_days':3,'execution_mode':'manual','review_required':True,
                'revision_limit':2,'input_requirements':'목표, 대상, 참고 자료를 알려주세요.','agent_id':None,'connection_id':None})
        path=config.DATA/'demo-accounts.json'
        with path.open('x') as f:
            os.chmod(path,0o600)
            json.dump(accounts,f,ensure_ascii=False,indent=2)
    print('Created local test accounts and clearly labeled sample catalog. Credentials: .local/demo-accounts.json')

if __name__=='__main__': seed()
