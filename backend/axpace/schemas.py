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
    visibility: Literal['public','unlisted','private'] = 'public'
    cover_color: str = '#e9efff'
    @field_validator('cover_color')
    @classmethod
    def color(cls,value):
        import re
        if not re.fullmatch(r'#[0-9a-fA-F]{6}',value): raise ValueError('Use a six-digit hex color')
        return value

class Connection(Body):
    name: str = Field(min_length=1,max_length=120)

class HarnessFile(Body):
    path: str = Field(min_length=1,max_length=300)
    text: str = Field(max_length=2*1024*1024)

class Harness(Body):
    document: str = Field(min_length=1,max_length=2*1024*1024)
    files: list[HarnessFile] = Field(default_factory=list,max_length=100)
    visibility: Literal['public','unlisted','private'] = 'private'
    title: str|None = Field(default=None,min_length=1,max_length=180)
    summary: str|None = Field(default=None,min_length=1,max_length=4000)
    category: str|None = Field(default=None,min_length=1,max_length=80)
