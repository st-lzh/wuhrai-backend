#!/usr/bin/env node

/**
 * 简单的MCP测试服务器
 * 提供基础工具用于演示MCP功能
 */

const { Server } = require('@modelcontextprotocol/sdk/server/index.js');
const { StdioServerTransport } = require('@modelcontextprotocol/sdk/server/stdio.js');
const {
  CallToolRequestSchema,
  ListToolsRequestSchema,
} = require('@modelcontextprotocol/sdk/types.js');

// 创建MCP服务器实例
const server = new Server(
  {
    name: 'test-mcp-server',
    version: '1.0.0',
  },
  {
    capabilities: {
      tools: {},
    },
  }
);

// 定义可用工具
const TOOLS = [
  {
    name: 'get_current_time',
    description: '获取当前系统时间',
    inputSchema: {
      type: 'object',
      properties: {
        format: {
          type: 'string',
          description: '时间格式 (iso, locale, timestamp)',
          enum: ['iso', 'locale', 'timestamp'],
        },
      },
    },
  },
  {
    name: 'calculate',
    description: '执行简单的数学计算',
    inputSchema: {
      type: 'object',
      properties: {
        expression: {
          type: 'string',
          description: '数学表达式 (例如: 2 + 2)',
        },
      },
      required: ['expression'],
    },
  },
  {
    name: 'get_weather',
    description: '获取模拟天气信息',
    inputSchema: {
      type: 'object',
      properties: {
        city: {
          type: 'string',
          description: '城市名称',
        },
      },
      required: ['city'],
    },
  },
  {
    name: 'echo',
    description: '回显输入的消息',
    inputSchema: {
      type: 'object',
      properties: {
        message: {
          type: 'string',
          description: '要回显的消息',
        },
      },
      required: ['message'],
    },
  },
];

// 处理工具列表请求
server.setRequestHandler(ListToolsRequestSchema, async () => {
  return {
    tools: TOOLS,
  };
});

// 处理工具调用请求
server.setRequestHandler(CallToolRequestSchema, async (request) => {
  const { name, arguments: args } = request.params;

  try {
    switch (name) {
      case 'get_current_time': {
        const format = args.format || 'iso';
        const now = new Date();
        let timeStr;

        switch (format) {
          case 'iso':
            timeStr = now.toISOString();
            break;
          case 'locale':
            timeStr = now.toLocaleString('zh-CN');
            break;
          case 'timestamp':
            timeStr = now.getTime().toString();
            break;
          default:
            timeStr = now.toISOString();
        }

        return {
          content: [
            {
              type: 'text',
              text: `当前时间: ${timeStr}`,
            },
          ],
        };
      }

      case 'calculate': {
        const expression = args.expression;
        // 简单的计算，仅支持基本运算
        // 注意: 在生产环境中应该使用更安全的表达式求值方法
        const result = eval(expression);

        return {
          content: [
            {
              type: 'text',
              text: `计算结果: ${expression} = ${result}`,
            },
          ],
        };
      }

      case 'get_weather': {
        const city = args.city;
        // 返回模拟天气数据
        const weatherData = {
          city: city,
          temperature: Math.floor(Math.random() * 30) + 10,
          condition: ['晴天', '多云', '小雨', '阴天'][Math.floor(Math.random() * 4)],
          humidity: Math.floor(Math.random() * 40) + 40,
        };

        return {
          content: [
            {
              type: 'text',
              text: JSON.stringify(weatherData, null, 2),
            },
          ],
        };
      }

      case 'echo': {
        const message = args.message;

        return {
          content: [
            {
              type: 'text',
              text: `回显: ${message}`,
            },
          ],
        };
      }

      default:
        throw new Error(`未知工具: ${name}`);
    }
  } catch (error) {
    return {
      content: [
        {
          type: 'text',
          text: `错误: ${error.message}`,
        },
      ],
      isError: true,
    };
  }
});

// 启动服务器
async function main() {
  const transport = new StdioServerTransport();
  await server.connect(transport);
  console.error('MCP测试服务器已启动');
}

main().catch((error) => {
  console.error('服务器错误:', error);
  process.exit(1);
});
