from typing import Any, Literal
from pydantic import BaseModel, ConfigDict, Field, field_validator

class Body(BaseModel):
    model_config = ConfigDict(extra='forbid')

class Login(Body):
    email: str = Field(min_length=3,max_length=320)
    password: str = Field(min_length=1,max_length=256)

class Recovery(Body):
    email: str = Field(min_length=3,max_length=320,pattern=r'^[^\s@]+@[^\s@]+\.[^\s@]+$')

class Signup(Recovery):
    password: str = Field(min_length=12,max_length=256)
    display_name: str = Field(min_length=1,max_length=100)
    @field_validator('display_name')
    @classmethod
    def nonblank_name(cls, value):
        if not value.strip(): raise ValueError('Display name is required')
        return value.strip()

class VerifyLink(Body):
    token_hash: str = Field(min_length=1,max_length=2048)
    type: Literal['recovery','invite','signup']

class Password(Body):
    password: str = Field(min_length=12,max_length=256)

class Environment(Body):
    title: str = Field(min_length=1,max_length=180)
    summary: str = Field(min_length=1,max_length=4000)
    category: str = Field(min_length=1,max_length=80)
    tools: list[str] = Field(default_factory=list,max_length=40)
    roles: list[str] = Field(default_factory=list,max_length=40)
    steps: list[str] = Field(default_factory=list,max_length=40)
    use_cases: list[str] = Field(default_factory=list,max_length=40)
    public_fields: list[Literal['tools','roles','steps','use_cases']] = Field(default_factory=lambda:['tools','roles','steps','use_cases'])
    configuration: dict[str,Any]|None = None
    cover_color: str = '#e9efff'
    @field_validator('cover_color')
    @classmethod
    def color(cls,value):
        import re
        if not re.fullmatch(r'#[0-9a-fA-F]{6}',value): raise ValueError('Use a six-digit hex color')
        return value

class Product(Body):
    environment_id: str
    title: str = Field(min_length=1,max_length=180)
    description: str = Field(min_length=1,max_length=8000)
    price_usd: float = Field(ge=0,le=1000000,allow_inf_nan=False)
    delivery_days: int = Field(default=3,ge=1,le=365)
    execution_mode: Literal['openai','external','manual']
    review_required: bool = True
    revision_limit: int = Field(default=1,ge=0,le=20)
    input_requirements: str = Field(default='',max_length=4000)
    agent_id: str|None = None
    connection_id: str|None = None

class Agent(Body):
    name: str = Field(min_length=1,max_length=120)
    model: str = Field(default='gpt-6-astra',max_length=120)
    instructions: str = Field(default='',max_length=100000)
    config: dict[str,Any] = Field(default_factory=dict)

class Credential(Body):
    api_key: str = Field(min_length=20,max_length=1000)

class Connection(Body):
    name: str = Field(min_length=1,max_length=120)

class NewOrder(Body):
    product_id: str
    brief: str = Field(min_length=1,max_length=20000)
    input_file_ids: list[str] = Field(default_factory=list,max_length=50)
    idempotency_key: str = Field(min_length=8,max_length=100)

class Action(Body):
    action: Literal['start','submit','approve','revise','complete','cancel','cancelled','retry','input','tool_result','approval','reconcile']
    text: str = Field(default='',max_length=100000)
    file_ids: list[str] = Field(default_factory=list,max_length=20)
    submission_id: str|None = Field(default=None,max_length=100)
    turn_id: str|None = None
    call_id: str|None = None
    event: dict[str,Any]|None = None

class Claim(Body):
    claim_id: str = Field(min_length=8,max_length=100)

class Report(Body):
    run_id: str
    progress: float|None = Field(default=None,ge=0,le=100)
    message: str = Field(default='',max_length=2000)
    error: str = Field(default='',max_length=2000)
    submission_id: str|None = Field(default=None,min_length=8,max_length=100)
    text: str = Field(default='',max_length=100000)
    file_ids: list[str] = Field(default_factory=list,max_length=20)

class ImportDocument(Body):
    name: str = Field(min_length=1,max_length=300)
    text: str = Field(max_length=2*1024*1024)

class ImportConfiguration(Body):
    provider: Literal['auto','openai','claude','skills'] = 'auto'
    documents: list[ImportDocument] = Field(min_length=1,max_length=100)
