#!/usr/bin/env python3
"""
简单的MCP测试服务器 (Python版本)
提供基础工具用于演示MCP功能
"""

import asyncio
import json
import sys
from datetime import datetime
from typing import Any
import math

# MCP协议消息处理
async def handle_initialize(params: dict) -> dict:
    """处理初始化请求"""
    return {
        "protocolVersion": "2024-11-05",
        "capabilities": {
            "tools": {}
        },
        "serverInfo": {
            "name": "python-test-mcp-server",
            "version": "1.0.0"
        }
    }

async def handle_list_tools(params: dict) -> dict:
    """处理工具列表请求"""
    tools = [
        {
            "name": "get_system_info",
            "description": "获取系统信息",
            "inputSchema": {
                "type": "object",
                "properties": {
                    "info_type": {
                        "type": "string",
                        "description": "信息类型 (platform, python_version, time)",
                        "enum": ["platform", "python_version", "time"]
                    }
                }
            }
        },
        {
            "name": "math_operation",
            "description": "执行数学运算",
            "inputSchema": {
                "type": "object",
                "properties": {
                    "operation": {
                        "type": "string",
                        "description": "运算类型",
                        "enum": ["sqrt", "pow", "factorial"]
                    },
                    "value": {
                        "type": "number",
                        "description": "输入值"
                    },
                    "exponent": {
                        "type": "number",
                        "description": "指数(仅用于pow运算)"
                    }
                },
                "required": ["operation", "value"]
            }
        },
        {
            "name": "text_analysis",
            "description": "文本分析工具",
            "inputSchema": {
                "type": "object",
                "properties": {
                    "text": {
                        "type": "string",
                        "description": "要分析的文本"
                    }
                },
                "required": ["text"]
            }
        }
    ]

    return {"tools": tools}

async def handle_call_tool(params: dict) -> dict:
    """处理工具调用请求"""
    tool_name = params.get("name")
    arguments = params.get("arguments", {})

    try:
        if tool_name == "get_system_info":
            info_type = arguments.get("info_type", "time")

            if info_type == "platform":
                import platform
                result = f"操作系统: {platform.system()} {platform.release()}"
            elif info_type == "python_version":
                import platform
                result = f"Python版本: {platform.python_version()}"
            else:  # time
                result = f"当前时间: {datetime.now().strftime('%Y-%m-%d %H:%M:%S')}"

            return {
                "content": [
                    {
                        "type": "text",
                        "text": result
                    }
                ]
            }

        elif tool_name == "math_operation":
            operation = arguments.get("operation")
            value = float(arguments.get("value"))

            if operation == "sqrt":
                result = math.sqrt(value)
                result_text = f"√{value} = {result}"
            elif operation == "pow":
                exponent = float(arguments.get("exponent", 2))
                result = math.pow(value, exponent)
                result_text = f"{value}^{exponent} = {result}"
            elif operation == "factorial":
                result = math.factorial(int(value))
                result_text = f"{int(value)}! = {result}"
            else:
                raise ValueError(f"未知运算: {operation}")

            return {
                "content": [
                    {
                        "type": "text",
                        "text": f"数学运算结果: {result_text}"
                    }
                ]
            }

        elif tool_name == "text_analysis":
            text = arguments.get("text", "")

            analysis = {
                "字符数": len(text),
                "单词数": len(text.split()),
                "行数": len(text.splitlines()),
                "是否包含数字": any(c.isdigit() for c in text),
                "是否全部大写": text.isupper(),
                "是否全部小写": text.islower()
            }

            result_text = "文本分析结果:\n" + "\n".join([f"- {k}: {v}" for k, v in analysis.items()])

            return {
                "content": [
                    {
                        "type": "text",
                        "text": result_text
                    }
                ]
            }

        else:
            raise ValueError(f"未知工具: {tool_name}")

    except Exception as e:
        return {
            "content": [
                {
                    "type": "text",
                    "text": f"错误: {str(e)}"
                }
            ],
            "isError": True
        }

async def process_message(message: dict) -> dict:
    """处理MCP消息"""
    method = message.get("method")
    params = message.get("params", {})

    if method == "initialize":
        result = await handle_initialize(params)
    elif method == "tools/list":
        result = await handle_list_tools(params)
    elif method == "tools/call":
        result = await handle_call_tool(params)
    else:
        result = {"error": f"未知方法: {method}"}

    return {
        "jsonrpc": "2.0",
        "id": message.get("id"),
        "result": result
    }

async def main():
    """主函数"""
    # 输出启动日志到stderr
    print("Python MCP测试服务器已启动", file=sys.stderr)

    # 从stdin读取消息，向stdout输出响应
    while True:
        try:
            # 读取一行JSON消息
            line = sys.stdin.readline()
            if not line:
                break

            # 解析消息
            message = json.loads(line)

            # 处理消息
            response = await process_message(message)

            # 输出响应
            print(json.dumps(response), flush=True)

        except json.JSONDecodeError as e:
            print(f"JSON解析错误: {e}", file=sys.stderr)
            continue
        except Exception as e:
            print(f"处理错误: {e}", file=sys.stderr)
            continue

if __name__ == "__main__":
    try:
        asyncio.run(main())
    except KeyboardInterrupt:
        print("\n服务器已停止", file=sys.stderr)
        sys.exit(0)
